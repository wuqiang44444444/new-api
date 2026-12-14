package model

import (
	"github.com/QuantumNous/new-api/setting"
	"gorm.io/gorm"
)

// The day comparison must also find owners with no recorded log at all.
func pendingArkInferenceOrMeter(tx *gorm.DB, start, end int64) *gorm.DB {
	return tx.Model(&ArkPrefixCache{}).Scopes(arkCacheExecutionScope).Where(`
		((created_at >= ? AND created_at < ? AND inference_log_due_at > 0)
		OR (meter_version IN ? AND funds_closed_at = 0 AND expires_at > ? AND
			((next_hour > 0 AND next_hour < ?) OR (state = ? AND created_at > 0 AND created_at < ?))))`,
		start, end, []string{ArkSessionLocalMeterVersion, setting.ArkSessionPlatformStorageMeter}, start, end, ArkCacheInferencePending, end)
}

func pendingArkStorageDelivery(tx *gorm.DB, start, end int64) *gorm.DB {
	return tx.Model(&ArkPrefixCacheHour{}).
		Joins("JOIN ark_prefix_caches ON ark_prefix_caches.id = ark_prefix_cache_hours.cache_id").
		Scopes(arkCacheExecutionScope).
		Where("hour_start >= ? AND hour_start < ? AND settled_at > 0 AND delivered_at = 0", start, end)
}

func verifyArkCacheStatementSource(tx *gorm.DB, userID int, start, end int64) error {
	for _, query := range []*gorm.DB{pendingArkInferenceOrMeter(tx, start, end), pendingArkStorageDelivery(tx, start, end)} {
		var users []int
		if err := query.Where("ark_prefix_caches.user_id = ?", userID).Limit(1).Pluck("ark_prefix_caches.user_id", &users).Error; err != nil {
			return err
		}
		if len(users) > 0 {
			return ErrBillingStatementSourceIncomplete
		}
	}
	return nil
}
