package model

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// The creation index is for discovery only. ID digests preserve byte identity
// across case-insensitive and trailing-space-insensitive database collations.
type AssetCreationRecord struct {
	ID             int64  `gorm:"primaryKey"`
	UserID         int    `gorm:"index:idx_asset_creator"`
	AppID          int    `gorm:"index:idx_asset_creator"`
	Scope          string `gorm:"size:80;index:idx_asset_creator"`
	Kind           string `gorm:"size:16;index:idx_asset_creator"`
	CreatedAt      int64  `gorm:"index:idx_asset_creator"`
	CreationID     string `gorm:"type:text"`
	CreationDigest string `gorm:"size:64;index"`
	CurrentID      string `gorm:"type:text"`
	CurrentDigest  string `gorm:"size:64;index"`
	Reference      string `gorm:"type:text"`
	Status         string `gorm:"size:32"`
	ObservedAt     int64
	Removed        bool
}

type AssetListItem struct {
	Object     string `json:"object"`
	ID         string `json:"id"`
	Model      string `json:"model"`
	Reference  string `json:"reference,omitempty"`
	Status     string `json:"status"`
	ObservedAt int64  `json:"observed_at"`
}
type AssetPosition struct {
	Time int64
	Row  string
}
type AssetListScope struct {
	User, App                          int
	Domain, Kind, Model, InternalGroup string
}

var ErrAssetIndexScopeUnavailable = errors.New("asset listing scope is unavailable")

// Freeze identity before I/O, never derive an observation's scope from the
// current channel after a potentially slow provider call.
func (channel *Channel) AssetObservationDomain(ctx context.Context) (string, string, error) {
	var domain, group string
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := channel.lockAssetGroupTenant(tx); err != nil {
			return err
		}
		if channel.AlertAssetRevision != "" && channel.AlertAssetRevision != ChannelAlertRevisionWithAssetKey(channel, "") {
			credential, err := getChannelAssetCredential(tx, channel.Id)
			if err != nil {
				return err
			}
			if credential == nil || channel.AlertAssetRevision != ChannelAlertRevisionWithAssetKey(channel, strings.TrimSpace(credential.AccessKeyID)+"|"+strings.TrimSpace(credential.SecretAccessKey)) {
				return ErrSeedanceSaveConflict
			}
		}
		binding, err := getChannelDefaultAssetGroup(tx, channel.Id)
		if err != nil {
			return err
		}
		if binding != nil {
			group = binding.ProviderGroupID
		}
		identity, err := getChannelAssetScopeIdentity(tx, channel.Id)
		if err != nil {
			return ErrAssetIndexScopeUnavailable
		}
		domain = channelAssetReuseScope(identity)
		return nil
	})
	return domain, group, err
}

func (s AssetListScope) Observe(ctx context.Context, requested string, item AssetListItem, removed bool) error {
	if s.User <= 0 || s.App <= 0 || s.Domain == "" || s.Domain == hostedPlatformReuseScope {
		return nil
	}
	db := DB.WithContext(ctx).Session(&gorm.Session{Logger: DB.Logger.LogMode(logger.Silent)})
	now := common.GetTimestamp()
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(item.ID)))
	if requested == "" {
		if item.ID == "" || removed {
			return nil
		}
		return db.Create(&AssetCreationRecord{UserID: s.User, AppID: s.App, Scope: s.Domain, Kind: s.Kind, CreationID: item.ID, CurrentID: item.ID, CreationDigest: hash, CurrentDigest: hash, Reference: item.Reference, Status: item.Status, CreatedAt: now, ObservedAt: now}).Error
	}
	lookup := fmt.Sprintf("%x", sha256.Sum256([]byte(requested)))
	if removed {
		// Hide every record of this exact opaque identifier in the frozen domain.
		return db.Model(&AssetCreationRecord{}).Where("scope = ? AND kind = ? AND removed = ? AND (creation_digest = ? OR current_digest = ?)", s.Domain, s.Kind, false, lookup, lookup).Updates(map[string]any{"removed": true, "observed_at": now}).Error
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var rows []AssetCreationRecord
		ids := []string{lookup}
		if requested != item.ID {
			ids = append(ids, hash)
		}
		if err := lockForUpdate(tx).Where("scope = ? AND kind = ? AND (creation_digest IN ? OR current_digest IN ?)", s.Domain, s.Kind, ids, ids).Limit(2).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) != 1 || rows[0].Removed || (rows[0].CurrentID != requested && rows[0].CreationID != requested) {
			return nil
		}
		if item.ID == "" || (rows[0].CurrentID != rows[0].CreationID && rows[0].CurrentID != item.ID) {
			return nil
		}
		changes := map[string]any{"observed_at": now, "current_id": item.ID, "current_digest": hash, "reference": item.Reference, "status": item.Status}
		return tx.Model(&rows[0]).Where("removed = ?", false).Updates(changes).Error
	})
}

func (s AssetListScope) Page(ctx context.Context, after AssetPosition, limit int) ([]AssetListItem, *AssetPosition, error) {
	out := make([]AssetListItem, 0)
	var next *AssetPosition
	if s.App <= 0 || s.User <= 0 || s.Domain == "" || limit < 1 || limit > 100 {
		return nil, nil, fmt.Errorf("invalid listing scope")
	}
	q := DB.WithContext(ctx).Where("user_id = ?", s.User).Order("created_at DESC, id DESC").Limit(limit + 1)
	if after.Row != "" {
		var id any = after.Row
		if s.Domain != hostedPlatformReuseScope {
			n, err := strconv.ParseInt(after.Row, 10, 64)
			if err != nil {
				return nil, nil, err
			}
			id = n
		}
		q = q.Where("(created_at < ? OR (created_at = ? AND id < ?))", after.Time, after.Time, id)
	}
	if s.Domain == hostedPlatformReuseScope {
		var rows []struct {
			ID                   string
			CreatedAt, UpdatedAt int64
		}
		q = q.Select("id", "created_at", "updated_at").Where("creator_app_id = ?", s.App)
		if s.Kind == "asset_group" {
			q = q.Model(&FunCloudHostedAssetGroup{})
		} else {
			q = q.Model(&FunCloudHostedAsset{}).Where("status = ?", FunCloudHostedAssetStatusReady)
		}
		if err := q.Find(&rows).Error; err != nil {
			return nil, nil, err
		}
		for i, row := range rows {
			if i == limit {
				next = &AssetPosition{rows[i-1].CreatedAt, rows[i-1].ID}
				break
			}
			item := AssetListItem{Object: s.Kind, ID: row.ID, Model: s.Model, ObservedAt: row.UpdatedAt, Status: "ready"}
			if s.Kind == "asset" {
				item.Reference = "asset://" + row.ID
			}
			out = append(out, item)
		}
	} else {
		var rows []AssetCreationRecord
		if s.Kind == "asset_group" && s.InternalGroup != "" {
			digest := fmt.Sprintf("%x", sha256.Sum256([]byte(s.InternalGroup)))
			q = q.Where("creation_digest <> ? AND current_digest <> ?", digest, digest)
		}
		if err := q.Where("app_id = ? AND scope = ? AND kind = ? AND removed = ?", s.App, s.Domain, s.Kind, false).Find(&rows).Error; err != nil {
			return nil, nil, err
		}
		for i, row := range rows {
			if i == limit {
				next = &AssetPosition{rows[i-1].CreatedAt, strconv.FormatInt(rows[i-1].ID, 10)}
				break
			}
			out = append(out, AssetListItem{Object: s.Kind, ID: row.CurrentID, Reference: row.Reference, Status: row.Status, Model: s.Model, ObservedAt: row.ObservedAt})
		}
	}
	return out, next, nil
}
