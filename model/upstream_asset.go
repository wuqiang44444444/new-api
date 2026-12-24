package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// AssetSummary is the only projection shared by the two lists.
type AssetSummary struct {
	AssetTimes        `gorm:"embedded" json:"-"`
	LastInferenceTime int64  `json:"-" gorm:"type:bigint"`
	FailedWithError   bool   `json:"-" gorm:"type:boolean"`
	ID                string `json:"id" gorm:"type:text;not null"`
	Name              string `json:"name" gorm:"type:varchar(255);not null"`
	GroupID           string `json:"asset_group_id,omitempty" gorm:"type:text"`
	MediaType         string `json:"media_type" gorm:"type:varchar(16);not null"`
	Status            string `json:"status" gorm:"type:varchar(16);not null"`
	CreatedAt         int64  `json:"created_at" gorm:"bigint;not null"`
}

type UpstreamAsset struct {
	// The digest makes opaque IDs byte-exact even on case-insensitive databases.
	// One owner per scope and ID, including tombstones. Never upsert an owner.
	// Reference-only rows reserve a changed provider ID in the same unique
	// namespace. Their parent digest never grants management access.
	ReferenceParent *string `json:"-" gorm:"type:char(64);uniqueIndex"`
	ScopeID         string  `json:"-" gorm:"primaryKey;type:char(64)"`
	Scope           string  `json:"-" gorm:"type:varchar(80);not null;index:idx_upstream_asset_owner"`
	UserID          int     `json:"-" gorm:"not null;index:idx_upstream_asset_owner"`
	GroupKey        string  `json:"-" gorm:"type:char(64);not null"`
	AssetSummary    `gorm:"embedded"`
}

type AssetListFilter struct {
	UpstreamListOptions
	GroupKind                        string
	Statuses, MediaTypes             []string
	Page, PageSize                   int
	Name, GroupID, MediaType, Status string
}

func assetRecordKey(scope, id string) string {
	digest := sha256.Sum256([]byte(scope + "\x00" + id))
	return hex.EncodeToString(digest[:])
}

func assetCatalogDB() *gorm.DB {
	return DB.Session(&gorm.Session{Logger: DB.Logger.LogMode(logger.Silent)})
}

func RecordUpstreamAsset(userID int, scope string, item AssetSummary) error {
	return RecordUpstreamAssetReference(userID, scope, item, "")
}

func ownedAssetQuery(userID int, scope, id string) *gorm.DB {
	return assetCatalogDB().Model(&UpstreamAsset{}).
		Where("reference_parent IS NULL AND scope_id = ? AND user_id = ? AND scope = ? AND status <> ?", assetRecordKey(scope, id), userID, scope, "deleted")
}

func OwnsUpstreamAsset(userID int, scope, id string) (bool, error) {
	var n int64
	err := ownedAssetQuery(userID, scope, id).Count(&n).Error
	return n == 1, err
}

// A concurrent refresh must never restore a deleted item. Empty values indicate
// fields omitted from an update acknowledgement.
func RefreshUpstreamAsset(userID int, scope, id, name, status string) error {
	updates := map[string]any{}
	if name != "" {
		updates["name"] = name
	}
	if status != "" {
		updates["status"] = status
	}
	q := ownedAssetQuery(userID, scope, id)
	if status == "processing" {
		q = q.Where("status = ?", "processing")
	}
	return q.Updates(updates).Error
}

func ListUpstreamAssets(userID int, scope string, f AssetListFilter) ([]AssetSummary, int64, error) {
	if scope == "" {
		return nil, 0, errors.New("missing asset scope")
	}
	q := assetCatalogDB().Model(&UpstreamAsset{}).Where("reference_parent IS NULL AND scope = ? AND status <> ?", scope, "deleted")
	q = f.filterGroups(q, scope)
	if f.GroupKind != "" {
		groups := assetCatalogDB().Model(&UpstreamAssetGroup{}).Select("group_key").
			Where("scope = ? AND user_id = ? AND group_kind = ? AND group_key IS NOT NULL", scope, userID, f.GroupKind)
		if f.GroupKind == AssetKindGeneral {
			// The internal default group is never registered as a customer group.
			q = q.Where("(group_key IN (?) OR group_key = ?)", groups, assetRecordKey(scope, ""))
		} else {
			q = q.Where("group_key IN (?)", groups)
		}
	}
	if len(f.Statuses) > 0 {
		q = q.Where("status IN ?", f.Statuses)
	}
	if len(f.MediaTypes) > 0 {
		q = q.Where("media_type IN ?", f.MediaTypes)
	}
	if f.GroupID != "" {
		q = q.Where("group_key = ?", assetRecordKey(scope, f.GroupID))
	}
	return listAssets(q, userID, f, false)
}

func ListHostedAssets(userID int, f AssetListFilter) ([]AssetSummary, int64, error) {
	q := assetCatalogDB().Model(&FunCloudHostedAsset{}).Where("status = ?", FunCloudHostedAssetStatusReady)
	if f.GroupID != "" {
		q = q.Where("group_id = ?", f.GroupID)
	}
	return listAssets(q, userID, f, true)
}

func filterAssetName(q *gorm.DB, name string) *gorm.DB {
	literal := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(name)
	return q.Where("LOWER(name) LIKE LOWER(?) ESCAPE '!'", "%"+literal+"%")
}

func listAssets(q *gorm.DB, userID int, f AssetListFilter, hosted bool) ([]AssetSummary, int64, error) {
	if userID <= 0 || f.Page < 1 || f.PageSize < 1 || f.PageSize > 100 || f.Page > 2147483647/f.PageSize {
		return nil, 0, errors.New("invalid asset list")
	}
	q = q.Where("user_id = ?", userID)
	if f.MediaType != "" {
		q = q.Where("media_type = ?", f.MediaType)
	}
	if f.Status != "" {
		q = q.Where("status = ?", f.Status)
	}
	if f.Name != "" {
		q = filterAssetName(q, f.Name)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	items := make([]AssetSummary, 0)
	columns := "id, name, group_id, media_type, status, created_at, last_inference_time"
	if hosted {
		columns += ", created_at * 1000000 AS provider_create_time, updated_at * 1000000 AS provider_update_time"
		q = q.Order("created_at DESC").Order("id DESC")
	} else {
		columns += ", provider_create_time, provider_update_time, failed_with_error"
		q = f.order(q, "scope_id")
	}
	err := q.Select(columns).Offset((f.Page - 1) * f.PageSize).Limit(f.PageSize).Find(&items).Error
	return items, total, err
}
