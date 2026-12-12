package model

import (
	"context"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	legacyUsageCoverageRepairMeterVersion = 14
	legacyUsageCoverageRepairRevision     = 1
	monthlySourceCoverageRepairRevision   = 2
	monthlySourceBillingRepairVersion     = 13<<8 | 3
)

// ResumeDailyReportCoverageRepairs advances eligible pre-fix failures once per
// repair under the existing lease. True means a repair is runnable and this
// worker pass should leave report and export-reference cleanup for later.
func ResumeDailyReportCoverageRepairs(ctx context.Context, now time.Time, taskID, runnerID string) (bool, error) {
	if BillingStatementsPaused() {
		return false, nil
	}
	if usageReportMeterVersion != legacyUsageCoverageRepairMeterVersion {
		return false, nil
	}
	local := now.In(UsageAnalyticsZone())
	before := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, local.Location()).Unix()
	if now.Unix() < before+dailyReportCloseDelay {
		before -= billingReportDaySeconds
	}
	var admitted, ready int64
	err := dailyReportStageTransaction(ctx, usageReportMainDB(ctx), taskID, runnerID, func(tx *gorm.DB) error {
		var err error
		admitted, err = resumeMonthlySourceCoverageFailures(tx, before, now.Unix())
		if err != nil {
			return err
		}
		oldDays := tx.Model(&usageReportDay{}).Select("start").
			Where("start > 0 AND start < ? AND meter_version = ? AND generation <> ''", before, 10)
		retries := tx.Model(&dailyReportRetry{}).Where("kind = ? AND release_version = ? AND start IN (?)",
			DailyReportUsage, legacyUsageCoverageRepairMeterVersion, oldDays).Session(&gorm.Session{})
		updated := retries.Where("coverage_issue = ? AND failure_reason = ? AND COALESCE(coverage_repair_revision, 0) < ?",
			true, "coverage", legacyUsageCoverageRepairRevision).Updates(map[string]any{
			"coverage_repair_revision": legacyUsageCoverageRepairRevision,
			"retry_at":                 gorm.Expr("CASE WHEN retry_at > ? THEN ? ELSE retry_at END", now.Unix(), now.Unix()),
		})
		if updated.Error != nil {
			return updated.Error
		}
		admitted += updated.RowsAffected
		return tx.Model(&dailyReportRetry{}).Where("start > 0 AND start < ? AND ("+currentDailyReportRetry+") AND retry_at <= ? AND COALESCE(repair_requested_at, 0) = 0",
			before, usageReportMeterVersion, billingReportReleaseVersion, now.Unix()).
			Where("(coverage_repair_revision = ? AND kind = ? AND start IN (?)) OR coverage_repair_revision = ?",
				legacyUsageCoverageRepairRevision, DailyReportUsage, oldDays, monthlySourceCoverageRepairRevision).
			Where("NOT EXISTS (SELECT 1 FROM daily_report_retries companion WHERE companion.start = daily_report_retries.start AND companion.retry_at > ? AND (CASE WHEN companion.kind = 'usage' THEN companion.release_version = ? ELSE companion.release_version = ? END))",
				now.Unix(), usageReportMeterVersion, billingReportReleaseVersion).Count(&ready).Error
	})
	if err == nil && admitted > 0 {
		common.SysLog("historical report coverage retries admitted: " + strconv.FormatInt(admitted, 10))
	}
	return ready > 0, err
}

// A pre-fix rejection without a decrease in candidate rows can have come from the
// monthly revision flag. Waking it does not bypass any publication check.
func resumeMonthlySourceCoverageFailures(tx *gorm.DB, before, now int64) (int64, error) {
	if BillingStatementsPaused() {
		return 0, nil
	}
	if billingReportReleaseVersion != monthlySourceBillingRepairVersion || !ShouldTrackBillingStatementRevision() {
		return 0, nil
	}
	candidates := func(kind string, releaseVersion int) *gorm.DB {
		return tx.Table("daily_report_retries AS r").Where(
			"r.start > 0 AND r.start < ? AND r.kind = ? AND r.release_version = ? AND r.coverage_issue = ? AND r.failure_reason = ? AND COALESCE(r.coverage_repair_revision, 0) < ? AND COALESCE(r.repair_requested_at, 0) = 0",
			before, kind, releaseVersion, true, "coverage", monthlySourceCoverageRepairRevision)
	}
	var billingDays, usageDays []int64
	if err := candidates(DailyReportBilling, billingReportReleaseVersion).
		Joins("JOIN billing_report_heads AS h ON h.start = r.start JOIN billing_report_generations AS g ON g.id = h.generation").
		Where("(COALESCE(g.original_replay_version, 0) < ? OR COALESCE(g.detail_projection_version, 0) < ?) AND g.as_of >= r.start + ?",
			CustomerOriginalReplayVersion, CustomerBillingDetailProjectionVersion, billingReportDaySeconds+dailyReportCloseDelay).
		Where("COALESCE(g.historical_source, '') = '' AND g.incomplete = ? AND g.rows > 0 AND g.upper_log_id > 0 AND g.rows <= r.candidate_rows", false).
		Pluck("r.start", &billingDays).Error; err != nil {
		return 0, err
	}
	if err := candidates(DailyReportUsage, usageReportMeterVersion).
		Joins("JOIN usage_report_days AS u ON u.start = r.start").
		Where("u.meter_version >= ? AND u.meter_version < ? AND u.as_of >= r.start + ?",
			usageReportBeforeImageRefundGrouping, usageReportMeterVersion, billingReportDaySeconds+dailyReportCloseDelay).
		Where("COALESCE(u.historical_source, '') = '' AND u.incomplete = ? AND u.source_rows > 0 AND u.upper_log_id > 0 AND u.source_rows <= r.candidate_rows", false).
		Pluck("r.start", &usageDays).Error; err != nil {
		return 0, err
	}
	if len(billingDays)+len(usageDays) == 0 {
		return 0, nil
	}
	monthSet := make(map[int64]bool)
	for _, days := range [][]int64{billingDays, usageDays} {
		for _, day := range days {
			monthSet[naturalMonthStartAt(day)] = false
		}
	}
	months := make([]int64, 0, len(monthSet))
	for month := range monthSet {
		months = append(months, month)
	}
	var qualifying []int64
	if err := tx.Model(&BillingStatementRetention{}).
		Where("period_start IN ? AND status = ?", months, BillingStatementRetentionPartial).
		Group("period_start").Having("COUNT(*) = COUNT(CASE WHEN detail = ? THEN 1 END)", billingStatementSourceRevisionUnavailable).
		Pluck("period_start", &qualifying).Error; err != nil {
		return 0, err
	}
	for _, month := range qualifying {
		monthSet[month] = true
	}
	var admitted int64
	for kind, days := range map[string][]int64{DailyReportBilling: billingDays, DailyReportUsage: usageDays} {
		eligible := days[:0]
		for _, day := range days {
			if monthSet[naturalMonthStartAt(day)] {
				eligible = append(eligible, day)
			}
		}
		if len(eligible) == 0 {
			continue
		}
		update := tx.Model(&dailyReportRetry{}).
			Where("start IN ? AND kind = ? AND release_version = ? AND coverage_issue = ? AND failure_reason = ? AND COALESCE(coverage_repair_revision, 0) < ?",
				eligible, kind, dailyReportReleaseVersion(kind), true, "coverage", monthlySourceCoverageRepairRevision).
			Updates(map[string]any{
				"coverage_repair_revision": monthlySourceCoverageRepairRevision,
				"retry_at":                 gorm.Expr("CASE WHEN retry_at > ? THEN ? ELSE retry_at END", now, now),
			})
		if update.Error != nil {
			return 0, update.Error
		}
		admitted += update.RowsAffected
	}
	return admitted, nil
}
