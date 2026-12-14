package model

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The existing source cursor table stores the append cursor at ID 1. The
// replay cursor advances over retained calendar days once per resolver version.
const billingReportReplayCursorID = 2

// Use the same independently versioned predicate for discovery, selection and migration.
const staleBillingReportGeneration = "(COALESCE(g.original_replay_version, 0) < ? OR COALESCE(g.detail_projection_version, 0) < ?)"

// DiscoverCustomerOriginalReplayDays runs under the report worker's existing
// lease. It schedules one historical day at a time and saves progress with the
// queue insert, so neither restart nor a failed publication loses the date.
// The result tells the local worker whether discovery can continue immediately.
func DiscoverCustomerOriginalReplayDays(ctx context.Context, today, now int64) (bool, error) {
	db := usageReportMainDB(ctx).WithContext(ctx)
	var ready []int64
	if err := db.Model(&billingReportRebuild{}).
		Where("start < ? AND COALESCE(check_after,0)<=?", today, now).
		Where("NOT EXISTS (SELECT 1 FROM daily_report_retries retry WHERE retry.start = billing_report_rebuilds.start AND "+currentDailyReportRetry+" AND retry.retry_at > ?)", usageReportMeterVersion, billingReportReleaseVersion, now).
		Limit(1).Pluck("start", &ready).Error; err != nil || len(ready) > 0 {
		return len(ready) > 0, err
	}
	// A surviving head or observation is durable evidence of a
	// missing projection even if its logs were removed after discovery.
	var gap int64
	err := db.Table("(SELECT start FROM billing_report_heads UNION SELECT start FROM usage_report_days UNION SELECT start FROM billing_report_observations) d").
		Select("d.start").Joins("LEFT JOIN billing_report_heads h ON h.start=d.start").Joins("LEFT JOIN usage_report_days u ON u.start=d.start").
		Where("d.start<? AND (h.start IS NULL OR u.start IS NULL)", today-dailyReportLookbackSeconds).
		Where("u.start IS NULL OR u.meter_version=?", usageReportMeterVersion).
		Where("h.start IS NULL OR EXISTS (SELECT 1 FROM billing_report_generations g WHERE g.id=h.generation AND g.original_replay_version=? AND g.detail_projection_version=?)", CustomerOriginalReplayVersion, CustomerBillingDetailProjectionVersion).
		Where("NOT EXISTS (SELECT 1 FROM billing_report_rebuilds r WHERE r.start=d.start)").
		Where("NOT EXISTS (SELECT 1 FROM daily_report_stages s WHERE s.start=d.start)").
		Where("NOT EXISTS (SELECT 1 FROM daily_report_retries r WHERE r.start=d.start AND "+currentDailyReportRetry+" AND r.retry_at>?)", usageReportMeterVersion, billingReportReleaseVersion, now).
		Order("d.start").Limit(1).Scan(&gap).Error
	if err != nil {
		return false, err
	}
	if gap != 0 {
		return true, db.Transaction(func(tx *gorm.DB) error {
			if err := lockReportHeads(tx, []int64{gap}); err != nil {
				return err
			}
			return queueMissingReportDay(tx, gap)
		})
	}
	cursor := billingReportSourceCursor{ID: billingReportReplayCursorID}
	err = db.Where("id = ?", cursor.ID).Take(&cursor).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		cursor.OriginalReplayVersion, cursor.DetailProjectionVersion, cursor.ReplayBefore =
			CustomerOriginalReplayVersion, CustomerBillingDetailProjectionVersion, today
		result := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&cursor)
		if result.Error != nil || result.RowsAffected != 1 {
			return false, result.Error
		}
	} else if err != nil {
		return false, err
	}
	if cursor.OriginalReplayVersion > CustomerOriginalReplayVersion || cursor.DetailProjectionVersion > CustomerBillingDetailProjectionVersion {
		return false, nil
	}

	before := cursor.ReplayBefore
	if cursor.OriginalReplayVersion != CustomerOriginalReplayVersion || cursor.DetailProjectionVersion != CustomerBillingDetailProjectionVersion {
		before = today
	}
	if before == 0 {
		found, err := discoverRestoredReportDay(ctx, db, cursor, today, now)
		if err != nil || found || cursor.HistoryReviewAt > now {
			return found, err
		}
		// Revisit retained source dates even after version discovery completed.
		// Only date keys are scanned; a complete day never enters the build queue.
		before = today - dailyReportLookbackSeconds + 86400
	}
	var candidate int64
	if err := db.Table("billing_report_heads AS h").Select("h.start").
		Joins("JOIN billing_report_generations AS g ON g.id = h.generation").
		Where("h.start < ? AND "+staleBillingReportGeneration, before, CustomerOriginalReplayVersion, CustomerBillingDetailProjectionVersion).
		Order("h.start DESC").Limit(1).Scan(&candidate).Error; err != nil {
		return false, err
	}
	logs := usageReportLogDB(ctx).WithContext(ctx)
	// Also discover retained days that have never been published.
	for range 4 {
		var at int64
		if err := logs.Model(&Log{}).Select("created_at").
			Where("created_at > ? AND created_at < ? AND type IN ?", candidate, before, []int{LogTypeConsume, LogTypeRefund}).
			Order("created_at DESC").Limit(1).Scan(&at).Error; err != nil {
			return false, err
		}
		var taskAt int64
		if err := db.Model(&Task{}).Select("finish_time").
			Where("finish_time > ? AND finish_time < ? AND status IN ?", candidate, before, TerminalTaskStatuses()).
			Order("finish_time DESC").Limit(1).Scan(&taskAt).Error; err != nil {
			return false, err
		}
		at = max(at, taskAt)
		if at == 0 {
			before = candidate
			break
		}
		date := time.Unix(at, 0).In(UsageAnalyticsZone())
		before = time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, date.Location()).Unix()
		if before <= candidate {
			before = candidate
			break
		}
		// Yesterday's missing projections belong to the joint initial run.
		// Version replay must never turn a first publication into a forced refresh.
		if before == today-billingReportDaySeconds {
			continue
		}
		var current int64
		if err := db.Table("billing_report_heads AS h").
			Joins("JOIN billing_report_generations g ON g.id = h.generation").
			Where("h.start = ? AND g.original_replay_version = ? AND g.detail_projection_version = ?",
				before, CustomerOriginalReplayVersion, CustomerBillingDetailProjectionVersion).Count(&current).Error; err != nil {
			return false, err
		}
		if current > 0 {
			if err := db.Model(&usageReportDay{}).Where("start = ? AND meter_version = ?", before, usageReportMeterVersion).
				Count(&current).Error; err != nil {
				return false, err
			}
		}
		if current == 0 {
			candidate = before
			break
		}
	}
	if before != candidate {
		candidate = 0 // The bounded scan will resume above the old head next cycle.
	}
	reviewAt := cursor.HistoryReviewAt
	if before == 0 {
		reviewAt = today + 86400
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		if candidate > 0 {
			if err := lockReportHeads(tx, []int64{candidate}); err != nil {
				return err
			}
		}
		result := tx.Model(&cursor).
			Where("COALESCE(original_replay_version, 0) = ? AND COALESCE(detail_projection_version, 0) = ? AND replay_before = ?",
				cursor.OriginalReplayVersion, cursor.DetailProjectionVersion, cursor.ReplayBefore).
			Updates(map[string]any{"original_replay_version": CustomerOriginalReplayVersion,
				"detail_projection_version": CustomerBillingDetailProjectionVersion, "replay_before": before,
				"history_review_at": reviewAt})
		if result.Error != nil || result.RowsAffected != 1 || candidate == 0 {
			return result.Error
		}
		return queueMissingReportDay(tx, candidate)
	})
	return before != 0, err
}

func queueMissingReportDay(tx *gorm.DB, start int64) error {
	// An existing checkpoint retains its revision until takeover.
	var stages int64
	if err := tx.Model(&dailyReportStage{}).Where("start=?", start).Count(&stages).Error; err != nil {
		return err
	}
	if stages > 0 {
		return nil
	}
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&billingReportRebuild{Start: start, RequestedAt: time.Now().UnixNano(), OriginalReplayVersion: CustomerOriginalReplayVersion, DetailProjectionVersion: CustomerBillingDetailProjectionVersion}).Error
}
