package model

import (
	"context"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

type dailyReportRepairApprovalKey struct{}

type dailyReportRepairApproval struct {
	start int64
	DailyReportRebuildRevision
}

// PrepareDailyReportRepair rechecks the requested projection in the worker's
// resource budget. A stale, equivalent, or unverified request leaves its
// published head intact and must be reviewed again before a new submission.
func PrepareDailyReportRepair(ctx context.Context, start int64, revision DailyReportRebuildRevision) (context.Context, bool, error) {
	work := context.WithValue(ctx, dailyReportRepairApprovalKey{}, dailyReportRepairApproval{start, revision})
	probe, cancel := context.WithTimeout(work, 8*time.Minute)
	defer cancel()
	day := time.Unix(start, 0).In(UsageAnalyticsZone())
	review, err := inspectHistoricalImageReports(probe, day, revision.RepairKind)
	if err != nil {
		return work, false, err
	}
	projection := review.Billing
	if revision.RepairKind == DailyReportUsage {
		projection = review.Usage
	}
	if projection.Generation == revision.ExpectedGeneration && projection.Status == "different" {
		return work, true, nil
	}
	err = discardDailyReportRepair(usageReportMainDB(ctx).WithContext(probe), start, revision)
	if err == nil {
		common.SysLog(fmt.Sprintf("historical image report repair skipped: date=%s kind=%s status=%s reason=%s",
			review.Date, revision.RepairKind, projection.Status, projection.Reason))
	}
	return work, false, err
}

func discardDailyReportRepair(db *gorm.DB, start int64, revision DailyReportRebuildRevision) error {
	return db.Transaction(func(tx *gorm.DB) error {
		removed := tx.Where("start = ? AND requested_at = ? AND repair_kind = ? AND expected_generation = ?",
			start, revision.RequestedAt, revision.RepairKind, revision.ExpectedGeneration).Delete(&billingReportRebuild{})
		if removed.Error != nil || removed.RowsAffected == 0 {
			return removed.Error
		}
		return tx.Where("start = ? AND kind = ? AND repair_requested_at = ?",
			start, revision.RepairKind, revision.RequestedAt).Delete(&dailyReportRetry{}).Error
	})
}
