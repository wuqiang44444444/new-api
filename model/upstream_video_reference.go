package model

import (
	"context"
	"errors"
	"strings"

	"gorm.io/gorm"
)

var ErrAssetReferenceConflict = errors.New("asset reference is not available")

// Keep the public management ID and its video-only reference in one transaction.
// The alias contains only digests. Its key stays reserved after deletion.
func RecordUpstreamAssetReference(userID int, scope string, item AssetSummary, referenceID string) error {
	if userID <= 0 || scope == "" || strings.TrimSpace(item.ID) == "" {
		return errors.New("invalid asset ownership")
	}
	row := UpstreamAsset{ScopeID: assetRecordKey(scope, item.ID), Scope: scope, UserID: userID, GroupKey: assetRecordKey(scope, item.GroupID), AssetSummary: item}
	return assetCatalogDB().Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		return row.bindVideoReference(tx, referenceID)
	})
}

func (row *UpstreamAsset) bindVideoReference(tx *gorm.DB, referenceID string) error {
	if referenceID == "" {
		return nil
	}
	key := assetRecordKey(row.Scope, referenceID)
	var existing UpstreamAsset
	result := tx.Where("reference_parent = ?", row.ScopeID).Limit(1).Find(&existing)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 0 {
		if existing.ScopeID != key {
			return ErrAssetReferenceConflict
		}
		return nil
	}
	if key == row.ScopeID {
		return nil
	}
	var count int64
	if err := tx.Model(&UpstreamAsset{}).Where("scope_id = ?", key).Count(&count).Error; err != nil {
		return err
	}
	if count != 0 {
		return ErrAssetReferenceConflict
	}
	return tx.Create(&UpstreamAsset{ScopeID: key, Scope: row.Scope, UserID: row.UserID, ReferenceParent: &row.ScopeID}).Error
}

// A late provider response must not grant video access after deletion.
func ConfirmUpstreamAssetReference(userID int, scope, id, referenceID string) error {
	return ConfirmUpstreamAssetDetails(userID, scope, id, referenceID, AssetSummary{})
}

func ConfirmUpstreamAssetDetails(userID int, scope, id, referenceID string, item AssetSummary) error {
	item.Status = "ready"
	return assetCatalogDB().Transaction(func(tx *gorm.DB) error {
		var row UpstreamAsset
		result := lockForUpdate(tx).Where("scope_id = ? AND user_id = ? AND scope = ? AND reference_parent IS NULL AND status <> ?", assetRecordKey(scope, id), userID, scope, "deleted").Limit(1).Find(&row)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 || (item.ProviderUpdateTime > 0 && row.ProviderUpdateTime > item.ProviderUpdateTime) {
			return ErrAssetReferenceConflict
		}
		if err := row.bindVideoReference(tx, referenceID); err != nil {
			return err
		}
		return tx.Model(&row).Where("status <> ?", "deleted").Updates(item.detailUpdates()).Error
	})
}

// Authorize the whole request on the selected connection. No remote operation
// runs while the channel is locked. Keys are opaque and byte-exact.
func (channel *Channel) OwnsVideoReferences(ctx context.Context, userID int, refs map[string]string) (bool, error) {
	keys, err := channel.AuthorizedVideoAssetKeys(ctx, userID, refs)
	return len(keys) > 0 && err == nil, err
}

// Return only the immutable, scope-specific parent keys for an accepted request.
func (channel *Channel) AuthorizedVideoAssetKeys(ctx context.Context, userID int, refs map[string]string) ([]string, error) {
	if userID <= 0 || channel.Id <= 0 || len(refs) == 0 {
		return nil, nil
	}
	var keysForUse []string
	err := assetCatalogDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := channel.lockAssetGroupTenant(tx); err != nil {
			return err
		}
		identity, err := getChannelAssetScopeIdentity(tx, channel.Id)
		if err != nil {
			return err
		}
		scope := channelAssetReuseScope(identity)
		keys := make([]string, 0, len(refs))
		expected := make(map[string]string, len(refs))
		for id, media := range refs {
			k := assetRecordKey(scope, id)
			keys = append(keys, k)
			expected[k] = media
		}
		// Read the effective reference and its owner in one snapshot. A
		// different management ID must never substitute for the issued ID.
		parents := tx.Model(&UpstreamAsset{}).Select("scope_id", "media_type").
			Where("user_id = ? AND scope = ? AND reference_parent IS NULL AND status <> ?", userID, scope, "deleted")
		aliases := tx.Model(&UpstreamAsset{}).Select("scope_id", "reference_parent").
			Where("user_id = ? AND scope = ? AND reference_parent IS NOT NULL", userID, scope)
		var owned []struct{ ScopeID, ParentKey, MediaType string }
		if err := tx.Table("(?) AS a", parents).
			Select("COALESCE(v.scope_id, a.scope_id) AS scope_id, a.scope_id AS parent_key, a.media_type").
			Joins("LEFT JOIN (?) AS v ON v.reference_parent = a.scope_id", aliases).
			Where("(a.scope_id IN ? AND v.scope_id IS NULL) OR v.scope_id IN ?", keys, keys).
			Find(&owned).Error; err != nil {
			return err
		}
		if len(owned) != len(refs) {
			return nil
		}
		for _, a := range owned {
			if expected[a.ScopeID] != a.MediaType {
				return nil
			}
		}
		for _, a := range owned {
			keysForUse = append(keysForUse, a.ParentKey)
		}
		return nil
	})
	return keysForUse, err
}
