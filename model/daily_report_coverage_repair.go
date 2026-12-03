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
)

// ResumeLegacyUsageCoverageRetries admits one new attempt under the corrected
// v10 migration rules, without changing the public report version. It reports
// whether this pass can process a repair that needs to keep cleanup separate.
func ResumeLegacyUsageCoverageRetries(ctx context.Context, now time.Time, taskID, runnerID string) (bool, error) {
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
		admitted = updated.RowsAffected
		return retries.Where("coverage_repair_revision = ? AND retry_at <= ?", legacyUsageCoverageRepairRevision, now.Unix()).
			Where("NOT EXISTS (SELECT 1 FROM daily_report_retries billing WHERE billing.start = daily_report_retries.start AND billing.kind = ? AND billing.release_version = ? AND billing.retry_at > ?)",
				DailyReportBilling, billingReportReleaseVersion, now.Unix()).Count(&ready).Error
	})
	if err == nil && admitted > 0 {
		common.SysLog("historical usage coverage retries admitted: " + strconv.FormatInt(admitted, 10))
	}
	return ready > 0, err
}
