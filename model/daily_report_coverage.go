package model

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

func readDailyReportLogUpperBound(ctx context.Context) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var row struct{ ID int64 }
	err := usageReportLogDB(ctx).WithContext(ctx).Model(&Log{}).Select("id").Order("id DESC").Limit(1).Scan(&row).Error
	return row.ID, err
}

func dailyReportKnownLogCleanup(ctx context.Context, db *gorm.DB, start int64) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if billingRetentionReadable() {
		var partial int64
		// This inventory reports shared gaps. Per-customer failures are checked by V2.
		if err := db.WithContext(ctx).Model(&BillingStatementRetention{}).
			Where("period_start = ? AND status = ?", naturalMonthStartAt(start), BillingStatementRetentionPartial).
			Where("NOT (user_id > 0 AND detail = ?)", billingStatementSourceLogWriteFailed).
			Limit(1).Count(&partial).Error; err != nil {
			return false, err
		}
		if partial > 0 {
			return true, nil
		}
	}
	cutoff, err := dailyReportLogCleanupCutoff(ctx, db)
	return cutoff > start, err
}

// A valid cleanup always starts at the oldest log. Seek through task metadata
// in bounded pages so older tasks and pending cleanups can fence publication.
func dailyReportLogCleanupCutoff(ctx context.Context, db *gorm.DB) (int64, error) {
	const pageSize = 100
	var cutoff int64
	statuses := []SystemTaskStatus{SystemTaskStatusPending, SystemTaskStatusRunning, SystemTaskStatusSucceeded, SystemTaskStatusFailed}
	for before := int64(0); ; {
		var cleanups []SystemTask
		query := db.WithContext(ctx).Select("id", "payload").Where("type = ? AND status IN ?", SystemTaskTypeLogCleanup, statuses)
		if before > 0 {
			query = query.Where("id < ?", before)
		}
		if err := query.Order("id DESC").Limit(pageSize).Find(&cleanups).Error; err != nil {
			return 0, err
		}
		for _, task := range cleanups {
			var scope struct {
				Cutoff int64 `json:"target_timestamp"`
			}
			if common.UnmarshalJsonStr(task.Payload, &scope) == nil {
				cutoff = max(cutoff, scope.Cutoff)
			}
		}
		if len(cleanups) < pageSize {
			return cutoff, nil
		}
		before = cleanups[len(cleanups)-1].ID
	}
}
