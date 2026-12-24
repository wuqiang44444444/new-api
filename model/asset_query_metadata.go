package model

import (
	"time"

	"gorm.io/gorm"
)

// Provider times and last_inference_time use Unix microseconds to preserve
// fractional provider updates. CreatedAt remains the local catalog
// order, including for older records without a provider timestamp.
type AssetTimes struct {
	ProviderCreateTime int64 `gorm:"type:bigint"`
	ProviderUpdateTime int64 `gorm:"type:bigint"`
}

func (t AssetTimes) addUpdates(values map[string]any) {
	if t.ProviderCreateTime > 0 {
		values["provider_create_time"] = t.ProviderCreateTime
	}
	if t.ProviderUpdateTime > 0 {
		values["provider_update_time"] = gorm.Expr("CASE WHEN provider_update_time > ? THEN provider_update_time ELSE ? END", t.ProviderUpdateTime, t.ProviderUpdateTime)
	}
}

func AssetTimestamp(ts int64) string {
	if ts <= 0 {
		return ""
	}
	return time.UnixMicro(ts).UTC().Format(time.RFC3339Nano)
}

func OwnedAssetSummary(userID int, scope, id string) (*AssetSummary, error) {
	var row UpstreamAsset
	r := ownedAssetQuery(userID, scope, id).Limit(1).Find(&row)
	if r.Error != nil || r.RowsAffected == 0 {
		return nil, r.Error
	}
	return &row.AssetSummary, nil
}

func OwnedGroupSummary(userID int, scope, id string) (*AssetGroupSummary, error) {
	var row UpstreamAssetGroup
	r := assetCatalogDB().Where("group_key = ? AND user_id = ? AND scope = ?", assetRecordKey(scope, id), userID, scope).Limit(1).Find(&row)
	if r.Error != nil || r.RowsAffected == 0 {
		return nil, r.Error
	}
	return &row.AssetGroupSummary, nil
}

func RefreshAssetGroupTimes(userID int, scope, id string, t AssetTimes) error {
	values := map[string]any{}
	t.addUpdates(values)
	if len(values) == 0 {
		return nil
	}
	return assetCatalogDB().Model(&UpstreamAssetGroup{}).Where("group_key = ? AND user_id = ? AND scope = ?", assetRecordKey(scope, id), userID, scope).Updates(values).Error
}

func (item AssetSummary) detailUpdates() map[string]any {
	updates := map[string]any{"status": item.Status, "failed_with_error": item.FailedWithError}
	item.AssetTimes.addUpdates(updates)
	if item.LastInferenceTime > 0 {
		updates["last_inference_time"] = gorm.Expr("CASE WHEN last_inference_time > ? THEN last_inference_time ELSE ? END", item.LastInferenceTime, item.LastInferenceTime)
	}
	return updates
}

func RefreshAssetDetails(userID int, scope, id string, item AssetSummary) error {
	q := ownedAssetQuery(userID, scope, id)
	if item.ProviderUpdateTime > 0 {
		q = q.Where("provider_update_time IS NULL OR provider_update_time <= ?", item.ProviderUpdateTime)
	}
	if item.Status == "processing" {
		q = q.Where("status = ?", "processing")
	}
	return q.Updates(item.detailUpdates()).Error
}

// Recording a use is monotonic. It must not advance the asset modification
// timestamp or revive an asset deleted after video submission.
func RecordAssetInference(userID int, hosted, upstream []string, submitted int64) error {
	if userID <= 0 || submitted <= 0 {
		return nil
	}
	if len(hosted) > 0 {
		err := assetCatalogDB().Model(&FunCloudHostedAsset{}).
			Where("user_id = ? AND id IN ? AND status = ?", userID, hosted, FunCloudHostedAssetStatusReady).
			Where("last_inference_time IS NULL OR last_inference_time < ?", submitted).
			UpdateColumn("last_inference_time", submitted).Error
		if err != nil {
			return err
		}
	}
	if len(upstream) == 0 {
		return nil
	}
	return assetCatalogDB().Model(&UpstreamAsset{}).
		Where("user_id = ? AND scope_id IN ? AND reference_parent IS NULL AND status <> ?", userID, upstream, "deleted").
		Where("last_inference_time IS NULL OR last_inference_time < ?", submitted).
		UpdateColumn("last_inference_time", submitted).Error
}
