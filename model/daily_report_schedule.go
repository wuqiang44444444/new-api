package model

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"
)

const dailyReportLookbackSeconds = 90 * billingReportDaySeconds

// Only internal SQL aliases are used. A verification does not change published AsOf.
func reportCheckedThrough(alias string) string {
	return fmt.Sprintf("(CASE WHEN %[1]s.checked_at > %[1]s.as_of THEN %[1]s.checked_at ELSE %[1]s.as_of END)", alias)
}

func NextDailyReportDay(ctx context.Context, today, now int64) (start int64, requestedAt int64, due bool, usageOnly bool, err error) {
	db := usageReportMainDB(ctx).WithContext(ctx)
	var usage []usageReportDay
	var billing []billingReportHead
	if err := db.Where("start BETWEEN ? AND ?", today-dailyReportLookbackSeconds, today-86400).Find(&usage).Error; err != nil {
		return 0, 0, false, false, err
	}
	if err := db.Where("start BETWEEN ? AND ?", today-dailyReportLookbackSeconds, today-86400).Find(&billing).Error; err != nil {
		return 0, 0, false, false, err
	}
	retry, err := dailyReportRetryDates(ctx, "", now)
	if err != nil {
		return 0, 0, false, false, err
	}

	usageAsOf := make(map[int64]int64, len(usage))
	for _, head := range usage {
		usageAsOf[head.Start] = max(head.AsOf, head.CheckedAt)
	}
	published := make(map[int64]int64, len(billing))
	for _, head := range billing {
		published[head.Start] = min(usageAsOf[head.Start], max(head.AsOf, head.CheckedAt))
	}
	yesterday, window := today-86400, today+dailyReportCloseDelay
	if now >= window && !retry[yesterday] && published[yesterday] < window {
		var queued billingReportRebuild
		err := db.Where("start = ?", yesterday).Limit(1).Find(&queued).Error
		return yesterday, queued.RequestedAt, true, false, err
	}
	// Do not let a long history of missing dates postpone the scheduled review.
	reviewDay := today - 2*86400
	if now >= window && !retry[reviewDay] && published[reviewDay] >= reviewDay+86400+dailyReportCloseDelay && published[reviewDay] < window {
		var queued billingReportRebuild
		err := db.Where("start=?", reviewDay).Limit(1).Find(&queued).Error
		return reviewDay, queued.RequestedAt, true, false, err
	}
	var request billingReportRebuild
	runnable := db.Where("start < ? AND COALESCE(check_after,0)<=?", today, now).Where("NOT EXISTS (SELECT 1 FROM daily_report_retries retry WHERE retry.start = billing_report_rebuilds.start AND "+currentDailyReportRetry+" AND retry.retry_at > ?)", usageReportMeterVersion, billingReportReleaseVersion, now)
	if now < window {
		runnable = runnable.Where("start <> ?", yesterday)
	}
	runnable = runnable.Order("requested_at ASC").Session(&gorm.Session{})
	err = runnable.Where("COALESCE(original_replay_version, 0) = 0").Take(&request).Error
	if err == nil {
		return request.Start, request.RequestedAt, true, false, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, 0, false, false, err
	}

	// An explicitly deferred day remains eligible even after it leaves the
	// rolling discovery window. Respect both projections' cooldowns.
	var retryDay struct {
		Start        int64
		NeedsBilling int
	}
	pending := db.Model(&dailyReportRetry{}).
		Select("start, MAX(CASE WHEN kind = ? THEN 1 ELSE 0 END) AS needs_billing", DailyReportBilling).
		Where("start > 0 AND start < ? AND "+currentDailyReportRetry, today, usageReportMeterVersion, billingReportReleaseVersion)
	if now < window {
		pending = pending.Where("start <> ?", yesterday)
	}
	err = pending.Group("start").Having("MAX(retry_at) <= ?", now).
		Order("MIN(retry_at) ASC, CASE WHEN MAX(COALESCE(coverage_repair_revision, 0)) > 0 THEN -start ELSE start END ASC").
		Limit(1).Find(&retryDay).Error
	if err != nil {
		return 0, 0, false, false, err
	}
	if retryDay.Start != 0 {
		var queued billingReportRebuild
		err = db.Where("start = ?", retryDay.Start).Limit(1).Find(&queued).Error
		return retryDay.Start, queued.RequestedAt, true, retryDay.NeedsBilling == 0 && queued.RequestedAt == 0, err
	}

	// Delivery timestamps have second precision. Recheck the boundary second
	// until checked_at advances, even after a prolonged worker outage.
	// A delivery bypasses the request queue. Only ordinary same-day charges
	// on a complete pair of projections can join the deferred window.
	var deferDays []int64
	for _, day := range []int64{yesterday, yesterday - 86400} {
		if now >= reportReviewAt(day) || published[day] < day+86400+dailyReportCloseDelay {
			continue
		}
		eligible, err := ordinaryReportDay(db, day)
		if err != nil {
			return 0, 0, false, false, err
		}
		if eligible {
			deferDays = append(deferDays, day)
		}
	}
	for index, source := range []struct {
		from, join, predicate string
		args                  []any
		hintOnly              bool
	}{
		{"task_billing_deliveries delivery LEFT JOIN tasks task ON task.id=delivery.task_row_id", "JOIN billing_report_heads report ON delivery.created_at >= report.start AND delivery.created_at < report.start + 86400", "delivery.delivered_at > 0 AND delivery.delivered_at >= " + reportCheckedThrough("report"), nil, false},
		{"task_billing_deliveries delivery JOIN tasks task ON task.id = delivery.task_row_id", "JOIN usage_report_days report ON task.finish_time >= report.start AND task.finish_time < report.start + 86400", "delivery.delivered_at > 0 AND delivery.delivered_at >= " + reportCheckedThrough("report"), nil, false},
		// A completed refund must win over a pending hint on the same day.
		{"tasks task", "JOIN usage_report_days report ON task.finish_time >= report.start AND task.finish_time < report.start + 86400", "task.video_refund_state = ? AND task.video_refund_completed_at > 0 AND task.video_refund_completed_at >= " + reportCheckedThrough("report"), []any{"refunded"}, false},
		{"tasks task", "JOIN usage_report_days report ON task.finish_time >= report.start AND task.finish_time < report.start + 86400", "task.video_refund_state = ? AND task.video_refund_requested_at > 0 AND task.video_refund_requested_at < ? AND " + reportCheckedThrough("report") + " <= task.video_refund_requested_at + ?", []any{"pending", now - overdueBillingRefundSeconds, overdueBillingRefundSeconds}, true},
	} {
		var found struct{ Start int64 }
		query := db.Table(source.from).Select("report.start").Joins(source.join).Where("report.start < ?", today)
		if now < window {
			query = query.Where("report.start <> ?", yesterday)
		}
		if index < 2 && len(deferDays) > 0 {
			query = query.Where("report.start NOT IN ? OR task.finish_time IS NULL OR task.finish_time < report.start OR task.finish_time >= report.start+86400 OR delivery.created_at < report.start OR delivery.created_at >= report.start+86400 OR delivery.event IS NULL OR delivery.event NOT IN ? OR delivery.after_quota < delivery.before_quota", deferDays, []string{"create", "complete", "adjustment"})
		}
		err := query.Where("NOT EXISTS (SELECT 1 FROM daily_report_retries retry WHERE retry.start = report.start AND "+currentDailyReportRetry+" AND retry.retry_at > ?)", usageReportMeterVersion, billingReportReleaseVersion, now).
			Where(source.predicate, source.args...).Limit(1).Take(&found).Error
		if err == nil {
			var queued billingReportRebuild
			err := db.Where("start = ?", found.Start).Limit(1).Find(&queued).Error
			if source.hintOnly && queued.CheckAfter > now {
				return found.Start, queued.RequestedAt, true, true, err
			}
			return found.Start, queued.RequestedAt, true, source.hintOnly && queued.RequestedAt == 0, err
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, 0, false, false, err
		}
	}
	var staleUsage usageReportDay
	stale := db.Select("start").Where("start < ?", today)
	if now < window {
		stale = stale.Where("start <> ?", yesterday)
	}
	err = stale.
		Where("generation <> '' AND COALESCE(meter_version, 0) < ?", usageReportMeterVersion).
		Where("NOT EXISTS (SELECT 1 FROM daily_report_retries retry WHERE retry.start = usage_report_days.start AND "+currentDailyReportRetry+" AND retry.retry_at > ?)", usageReportMeterVersion, billingReportReleaseVersion, now).
		Order("start DESC").Take(&staleUsage).Error
	if err == nil {
		var billingStale int64
		err := db.Table("billing_report_heads AS h").Joins("JOIN billing_report_generations g ON g.id = h.generation").
			Where("h.start = ? AND "+staleBillingReportGeneration,
				staleUsage.Start, CustomerOriginalReplayVersion, CustomerBillingDetailProjectionVersion).Count(&billingStale).Error
		var queued billingReportRebuild
		if err == nil {
			err = db.Where("start = ?", staleUsage.Start).Limit(1).Find(&queued).Error
		}
		return staleUsage.Start, queued.RequestedAt, true, billingStale == 0 && queued.RequestedAt == 0, err
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, 0, false, false, err
	}
	err = runnable.Where("original_replay_version > 0").Take(&request).Error
	if err == nil {
		return request.Start, request.RequestedAt, true, false, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, 0, false, false, err
	}
	// A checkpoint can outlive both the discovery window and the lease.
	var abandoned dailyReportStage
	err = db.Select("start").Where("start<?", today-dailyReportLookbackSeconds).
		Where("NOT EXISTS (SELECT 1 FROM daily_report_retries r WHERE r.start=daily_report_stages.start AND "+currentDailyReportRetry+" AND r.retry_at>?)", usageReportMeterVersion, billingReportReleaseVersion, now).
		Where("NOT EXISTS (SELECT 1 FROM billing_report_rebuilds r WHERE r.start=daily_report_stages.start)").Order("start").Limit(1).Find(&abandoned).Error
	if err != nil || abandoned.Start != 0 {
		return abandoned.Start, 0, abandoned.Start != 0, false, err
	}
	for day := today - dailyReportLookbackSeconds; day < yesterday; day += 86400 {
		if !retry[day] && published[day] < day+billingReportDaySeconds+dailyReportCloseDelay {
			return day, 0, true, false, nil
		}
	}
	// A late initial publication does not restart the observation period.
	for day := yesterday - 86400; day >= today-dailyReportLookbackSeconds; day -= 86400 {
		if !retry[day] && now >= reportReviewAt(day) && published[day] < reportReviewAt(day) {
			return day, 0, true, false, nil
		}
	}
	// A published historical day can still be missing its independent
	// review prerequisite, even when the original append cursor is exhausted.
	var old billingReportHead
	online, err := onlineReviewHeads(db)
	if err != nil {
		return 0, 0, false, false, err
	}
	err = online.Select("h.start").
		Joins("JOIN billing_report_generations g ON g.id=h.generation AND g.start=h.start").
		Where("h.start<? AND "+reportCheckedThrough("h")+" < h.start+? AND g.published=? AND g.incomplete=? AND COALESCE(g.historical_source,'')=''", today-dailyReportLookbackSeconds, 2*86400+dailyReportCloseDelay, true, false).
		Where("NOT EXISTS (SELECT 1 FROM daily_report_retries retry WHERE retry.start=h.start AND "+currentDailyReportRetry+" AND retry.retry_at>?)", usageReportMeterVersion, billingReportReleaseVersion, now).
		Where("NOT EXISTS (SELECT 1 FROM billing_report_rebuilds r WHERE r.start=h.start)").
		Order("h.start").Limit(1).Scan(&old).Error
	return old.Start, 0, old.Start > 0, false, err
}
