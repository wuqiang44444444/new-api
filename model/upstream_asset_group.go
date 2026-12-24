package model

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"gorm.io/gorm"
)

type AssetGroupSummary struct {
	AssetTimes  `gorm:"embedded" json:"-"`
	ID          string `json:"id" gorm:"type:text;not null"`
	Name        string `json:"name" gorm:"type:varchar(255);not null"`
	Description string `json:"description,omitempty" gorm:"type:varchar(512)"`
	GroupKind   string `json:"group_kind" gorm:"type:varchar(16);not null"`
	CreatedAt   int64  `json:"created_at" gorm:"bigint;not null"`
}

// An unfinished verification has only a scoped session digest, no token, H5 URL
// or public group ID. GroupKey becomes non-null exactly once, on confirmation.
type UpstreamAssetGroup struct {
	RecordKey         string  `json:"-" gorm:"primaryKey;type:char(64)"`
	GroupKey          *string `json:"-" gorm:"uniqueIndex;type:char(64)"`
	Scope             string  `json:"-" gorm:"type:varchar(80);not null;index:idx_upstream_group_owner"`
	UserID            int     `json:"-" gorm:"not null;index:idx_upstream_group_owner"`
	AssetGroupSummary `gorm:"embedded"`
}

// RegisterCustomerGroup and ConfigureDefaultAssetGroup serialize the local
// checks and writes on the same channel row, after all provider I/O.
func (channel *Channel) RegisterCustomerGroup(userID int, scope string, item AssetGroupSummary, session string) error {
	return assetCatalogDB().Transaction(func(tx *gorm.DB) error {
		if err := channel.lockAssetGroupTenant(tx); err != nil {
			return err
		}
		identity, err := getChannelAssetScopeIdentity(tx, channel.Id)
		if err != nil {
			return err
		}
		if channelAssetReuseScope(identity) != scope {
			return errors.New("asset scope changed")
		}
		internal, err := getChannelDefaultAssetGroup(tx, channel.Id)
		if err != nil {
			return err
		}
		if internal != nil && channel.defaultGroupLookupID(internal.ProviderGroupID) == item.ID {
			return errors.New("reserved asset group")
		}
		if session != "" {
			return confirmVerifiedAssetGroup(tx, userID, scope, session, item.ID)
		}
		return registerAssetGroupSummary(tx, userID, scope, item)
	})
}

func (channel *Channel) defaultGroupLookupID(id string) string {
	p := channel.GetOtherSettings().AssetUpstreamProtocol
	if p == dto.AssetUpstreamProtocolJDCloud || p == dto.AssetUpstreamProtocolJDCloudRY {
		return id
	}
	return strings.TrimSpace(id)
}

func (channel *Channel) checkDefaultGroupOwnership(tx *gorm.DB, id string) error {
	p := channel.GetOtherSettings().AssetUpstreamProtocol
	if p == "" || p == dto.AssetUpstreamProtocolNone || p == dto.AssetUpstreamProtocolFunCloudHosted {
		return nil
	}
	identity, err := getChannelAssetScopeIdentity(tx, channel.Id)
	if err != nil {
		return err
	}
	var n int64
	key := assetRecordKey(channelAssetReuseScope(identity), channel.defaultGroupLookupID(id))
	if err := tx.Model(&UpstreamAssetGroup{}).Where("group_key = ?", key).Count(&n).Error; err != nil {
		return err
	}
	if n != 0 {
		return errors.New("default asset group already belongs to a customer")
	}
	return nil
}

func recordUpstreamAssetGroup(tx *gorm.DB, userID int, scope, id, name, description string) error {
	return registerAssetGroupSummary(tx, userID, scope, AssetGroupSummary{ID: id, Name: name, Description: description})
}

func registerAssetGroupSummary(tx *gorm.DB, userID int, scope string, item AssetGroupSummary) error {
	id := item.ID
	item.GroupKind = AssetKindGeneral
	if userID <= 0 || scope == "" || strings.TrimSpace(id) == "" {
		return errors.New("invalid asset group owner")
	}
	key := assetRecordKey(scope, id)
	return tx.Create(&UpstreamAssetGroup{
		RecordKey: key, GroupKey: &key, UserID: userID, Scope: scope,
		AssetGroupSummary: item,
	}).Error
}

func RecordAssetVerificationOwner(userID int, scope, session string) error {
	if userID <= 0 || scope == "" || strings.TrimSpace(session) == "" {
		return errors.New("invalid verification owner")
	}
	return assetCatalogDB().Create(&UpstreamAssetGroup{
		RecordKey: assetRecordKey("verification:"+scope, session), UserID: userID, Scope: scope,
		AssetGroupSummary: AssetGroupSummary{GroupKind: AssetKindRealPerson},
	}).Error
}

func verificationOwner(tx *gorm.DB, userID int, scope, session string) *gorm.DB {
	return tx.Model(&UpstreamAssetGroup{}).Where("record_key = ? AND user_id = ? AND scope = ? AND group_kind = ?",
		assetRecordKey("verification:"+scope, session), userID, scope, AssetKindRealPerson)
}

func OwnsAssetVerification(userID int, scope, session string) (bool, error) {
	var n int64
	err := verificationOwner(assetCatalogDB(), userID, scope, session).Count(&n).Error
	return n == 1, err
}

// Concurrent successful polls can confirm the same group. A different session,
// owner or group cannot overwrite the first association.
func confirmVerifiedAssetGroup(tx *gorm.DB, userID int, scope, session, id string) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("missing verified group")
	}
	key := assetRecordKey(scope, id)
	result := verificationOwner(tx, userID, scope, session).Where("group_key IS NULL").Updates(map[string]any{"group_key": key, "id": id, "created_at": common.GetTimestamp()})
	if result.Error != nil || result.RowsAffected == 1 {
		return result.Error
	}
	var n int64
	if err := verificationOwner(tx, userID, scope, session).Where("group_key = ?", key).Count(&n).Error; err != nil {
		return err
	}
	if n != 1 {
		return errors.New("verification group ownership mismatch")
	}
	return nil
}

func OwnsUpstreamAssetGroup(userID int, scope, id, kind string) (bool, error) {
	q := assetCatalogDB().Model(&UpstreamAssetGroup{}).Where("group_key = ? AND user_id = ? AND scope = ?", assetRecordKey(scope, id), userID, scope)
	if kind != "" {
		q = q.Where("group_kind = ?", kind)
	}
	var n int64
	err := q.Count(&n).Error
	return n == 1, err
}

type AssetGroupListFilter struct {
	UpstreamListOptions
	Page, PageSize  int
	Name, GroupKind string
}

func ListUpstreamAssetGroups(userID int, scope string, f AssetGroupListFilter) ([]AssetGroupSummary, int64, error) {
	if scope == "" {
		return nil, 0, errors.New("missing asset scope")
	}
	q := assetCatalogDB().Model(&UpstreamAssetGroup{}).Where("scope = ? AND group_key IS NOT NULL", scope)
	q = f.filterGroups(q, scope)
	if f.GroupKind != "" {
		q = q.Where("group_kind = ?", f.GroupKind)
	}
	return listAssetGroups(q, userID, f, false)
}

func ListHostedAssetGroups(userID int, f AssetGroupListFilter) ([]AssetGroupSummary, int64, error) {
	return listAssetGroups(assetCatalogDB().Model(&FunCloudHostedAssetGroup{}), userID, f, true)
}

func listAssetGroups(q *gorm.DB, userID int, f AssetGroupListFilter, hosted bool) ([]AssetGroupSummary, int64, error) {
	if userID <= 0 || f.Page < 1 || f.PageSize < 1 || f.PageSize > 100 || f.Page > 2147483647/f.PageSize {
		return nil, 0, errors.New("invalid asset group list")
	}
	q = q.Where("user_id = ?", userID)
	if f.Name != "" {
		q = filterAssetName(q, f.Name)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	columns := []string{"id", "name", "description", "created_at"}
	if !hosted {
		columns = append(columns, "group_kind", "provider_create_time", "provider_update_time")
		q = f.order(q, "group_key")
	} else {
		columns = append(columns, "created_at * 1000000 AS provider_create_time", "updated_at * 1000000 AS provider_update_time")
		q = q.Order("created_at DESC").Order("id DESC")
	}
	rows := make([]AssetGroupSummary, 0)
	err := q.Select(columns).Offset((f.Page - 1) * f.PageSize).Limit(f.PageSize).Find(&rows).Error
	if hosted {
		for i := range rows {
			rows[i].GroupKind = AssetKindGeneral
		}
	}
	return rows, total, err
}
