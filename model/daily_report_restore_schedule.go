package model

import (
	"context"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A restored backup can contain only old log IDs. Check the frozen source
// boundary periodically after version discovery, even if the append cursor
// has already passed those IDs. Each call checks at most one date.
func discoverRestoredReportDay(ctx context.Context, db *gorm.DB, cursor billingReportSourceCursor, today, now int64) (bool, error) {
	if cursor.RestorationReviewAt > now {
		return false, nil
	}
	before := cursor.RestorationBefore
	if before == 0 {
		before = today
	}
	type evidence struct {
		Start      int64
		SourceRows int64
		UpperLogID int64
		Kind       string
	}
	var bill, usage evidence
	if err := db.Table("billing_report_heads AS h").
		Select("h.start, g.rows AS source_rows, g.upper_log_id").
		Joins("JOIN billing_report_generations g ON g.id = h.generation").
		Where("h.start < ? AND g.historical_source <> ''", before).
		Order("h.start DESC").Limit(1).Scan(&bill).Error; err != nil {
		return false, err
	}
	if err := db.Model(&usageReportDay{}).Select("start, source_rows, upper_log_id").
		Where("start < ? AND historical_source <> ''", before).
		Order("start DESC").Limit(1).Scan(&usage).Error; err != nil {
		return false, err
	}
	bill.Kind, usage.Kind = DailyReportBilling, DailyReportUsage
	day := max(bill.Start, usage.Start)
	ready := false
	reviewAt := int64(0)
	if day == 0 {
		reviewAt = now + int64(dailyReportCoverageRetryDelay.Seconds())
	} else {
		for _, source := range []evidence{bill, usage} {
			if source.Start != day {
				continue
			}
			upper := source.UpperLogID
			if upper <= 0 || source.SourceRows <= 0 {
				var err error
				upper, err = dailyReportLogUpperBound(ctx)
				if err != nil {
					return false, err
				}
			}
			coverage, err := readDailyReportDateCoverage(ctx, day, source.Kind, upper)
			if err != nil {
				return false, err
			}
			ready = ready || coverage.Rows >= max(source.SourceRows, 1)
		}
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		updated := tx.Model(&cursor).Where("original_replay_version = ? AND detail_projection_version = ? AND "+
			"COALESCE(restoration_before, 0) = ? AND COALESCE(restoration_review_at, 0) = ?",
			cursor.OriginalReplayVersion, cursor.DetailProjectionVersion, cursor.RestorationBefore, cursor.RestorationReviewAt).
			Updates(map[string]any{"restoration_before": day, "restoration_review_at": reviewAt})
		if updated.Error != nil || updated.RowsAffected != 1 || !ready {
			return updated.Error
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&billingReportRebuild{
			Start: day, RequestedAt: time.Now().UnixNano(), OriginalReplayVersion: CustomerOriginalReplayVersion,
			DetailProjectionVersion: CustomerBillingDetailProjectionVersion,
		}).Error
	})
	return day != 0, err
}
