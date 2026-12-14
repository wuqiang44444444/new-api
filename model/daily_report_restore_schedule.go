package model

import (
	"context"
	"errors"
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
	var bill, usage int64
	if err := db.Table("billing_report_heads AS h").Select("h.start").
		Joins("JOIN billing_report_generations g ON g.id = h.generation").
		Where("h.start < ? AND (g.incomplete = ? OR g.historical_source <> '')", before, true).
		Where("g.original_replay_version=? AND g.detail_projection_version=?", CustomerOriginalReplayVersion, CustomerBillingDetailProjectionVersion).
		Order("h.start DESC").Limit(1).Scan(&bill).Error; err != nil {
		return false, err
	}
	if err := db.Model(&usageReportDay{}).Select("start").
		Where("start < ? AND meter_version=? AND (incomplete = ? OR historical_source <> '')", before, usageReportMeterVersion, true).
		Order("start DESC").Limit(1).Scan(&usage).Error; err != nil {
		return false, err
	}
	day := max(bill, usage)
	reviewAt := int64(0)
	ready := day != 0 && usageReportMainDB(ctx) == usageReportLogDB(ctx) && DailyReportSourceSupported()
	if day == 0 {
		reviewAt = now + int64(dailyReportCoverageRetryDelay.Seconds())
	} else if ready {
		if err := checkDailyReportArchive(db, day); errors.Is(err, errDailyReportArchived) {
			ready = false
		} else if err != nil {
			return false, err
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
		if err := lockReportHeads(tx, []int64{day}); err != nil {
			return err
		}
		// A retry, including one already due, owns its own schedule.
		var n int64
		if err := tx.Model(&dailyReportRetry{}).Where("start=? AND "+currentDailyReportRetry, day, usageReportMeterVersion, billingReportReleaseVersion).Count(&n).Error; err != nil || n != 0 {
			return err
		}
		if err := tx.Model(&dailyReportStage{}).Where("start=?", day).Count(&n).Error; err != nil || n != 0 {
			return err
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&billingReportRebuild{Start: day, RequestedAt: time.Now().UnixNano(), SourceCheck: true}).Error
	})
	return day != 0, err
}
