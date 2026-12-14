package model

import (
	"context"
	"errors"
	"net"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type dailyReportRetry struct {
	Start                  int64  `gorm:"primaryKey;autoIncrement:false"`
	Kind                   string `gorm:"primaryKey;size:12"`
	CoverageIssue          bool
	CandidateRows          *int64
	FailureReason          string `gorm:"size:24"`
	ReleaseVersion         int
	RetryAt                int64 `gorm:"index"`
	CoverageRepairRevision int
	RepairRequestedAt      int64
}

const (
	DailyReportUsage   = "usage"
	DailyReportBilling = "billing"
)

const dailyReportCoverageRetryDelay = 24 * time.Hour

const billingReportReleaseVersion = CustomerOriginalReplayVersion<<8 | CustomerBillingDetailProjectionVersion

func dailyReportReleaseVersion(kind string) int {
	if kind == DailyReportUsage {
		return usageReportMeterVersion
	}
	return billingReportReleaseVersion
}

// Compare each parameter with the version column so PostgreSQL infers its numeric type.
const currentDailyReportRetry = "CASE WHEN kind = 'usage' THEN release_version = ? ELSE release_version = ? END"

func dailyReportRetryDates(ctx context.Context, kind string, now int64) (map[int64]bool, error) {
	var dates []int64
	query := usageReportMainDB(ctx).WithContext(ctx).Model(&dailyReportRetry{}).Where("retry_at > ? AND "+currentDailyReportRetry, now, usageReportMeterVersion, billingReportReleaseVersion)
	if kind != "" {
		query = query.Where("kind = ?", kind)
	}
	err := query.Pluck("start", &dates).Error
	out := make(map[int64]bool, len(dates))
	for _, start := range dates {
		out[start] = true
	}
	return out, err
}

func DeferDailyReportDate(ctx context.Context, start int64, kind string, failure error) error {
	return deferDailyReportDate(usageReportMainDB(ctx).WithContext(ctx), start, kind, failure, nil)
}

func dailyReportRetryPolicy(failure error) (string, time.Duration) {
	var timeout net.Error
	switch {
	case errors.Is(failure, ErrDailyReportResourcePressure):
		return "resources", time.Minute
	case errors.Is(failure, errBillingReviewConflict):
		return "review_conflict", dailyReportCoverageRetryDelay
	case errors.Is(failure, errDailyReportArchived):
		return "archive_review", dailyReportCoverageRetryDelay
	case errors.Is(failure, errDailyReportCoverageDecreased):
		return "coverage", dailyReportCoverageRetryDelay
	case errors.Is(failure, errMissingReportSource):
		return "missing_source", dailyReportCoverageRetryDelay
	case errors.Is(failure, ErrDailyReportDeferred):
		return "related_day", 10 * time.Minute
	case errors.Is(failure, context.DeadlineExceeded), errors.As(failure, &timeout) && timeout.Timeout():
		return "timeout", 10 * time.Minute
	default:
		return "failed", 10 * time.Minute
	}
}

func deferDailyReportDate(db *gorm.DB, start int64, kind string, failure error, candidateRows *int64) error {
	approval, targeted := db.Statement.Context.Value(dailyReportRepairApprovalKey{}).(dailyReportRepairApproval)
	if targeted && approval.start == start && approval.RepairKind == kind {
		return db.Transaction(func(tx *gorm.DB) error {
			var request billingReportRebuild
			err := lockForUpdate(tx).Where("start = ? AND requested_at = ? AND repair_kind = ? AND expected_generation = ?",
				start, approval.RequestedAt, kind, approval.ExpectedGeneration).Take(&request).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil // A stale attempt cannot defer newer work.
			}
			if err != nil {
				return err
			}
			return storeDailyReportRetry(tx, start, kind, failure, candidateRows, approval.RequestedAt)
		})
	}
	if errors.Is(failure, errBillingReviewConflict) {
		// A refresh that superseded the rejected stage must remain runnable.
		revision := dailyReportRequestRevision(db.Statement.Context, start)
		return db.Transaction(func(tx *gorm.DB) error {
			var request billingReportRebuild
			if err := lockForUpdate(tx).Where("start = ?", start).Limit(1).Find(&request).Error; err != nil {
				return err
			}
			if request.RequestedAt != revision {
				return nil
			}
			return storeDailyReportRetry(tx, start, kind, failure, candidateRows, 0)
		})
	}
	return storeDailyReportRetry(db, start, kind, failure, candidateRows, 0)
}

func storeDailyReportRetry(db *gorm.DB, start int64, kind string, failure error, candidateRows *int64, repairRequestedAt int64) error {
	reason, delay := dailyReportRetryPolicy(failure)
	coverageIssue := errors.Is(failure, errMissingReportSource) || errors.Is(failure, errDailyReportCoverageDecreased) || errors.Is(failure, errDailyReportArchived)
	row := dailyReportRetry{Start: start, Kind: kind, RetryAt: common.GetTimestamp() + int64(delay.Seconds()), CoverageIssue: coverageIssue, ReleaseVersion: dailyReportReleaseVersion(kind), CandidateRows: candidateRows, FailureReason: reason, RepairRequestedAt: repairRequestedAt}
	if errors.Is(failure, ErrDailyReportResourcePressure) {
		// A capacity decision must never replace a recorded coverage problem.
		return db.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "start"}, {Name: "kind"}},
			DoUpdates: clause.Assignments(map[string]any{
				"repair_requested_at": gorm.Expr("CASE WHEN daily_report_retries.coverage_issue = ? THEN daily_report_retries.repair_requested_at ELSE ? END", true, row.RepairRequestedAt),
				"retry_at":            gorm.Expr("CASE WHEN daily_report_retries.coverage_issue = ? THEN daily_report_retries.retry_at ELSE ? END", true, row.RetryAt),
				"release_version":     gorm.Expr("CASE WHEN daily_report_retries.coverage_issue = ? THEN daily_report_retries.release_version ELSE ? END", true, row.ReleaseVersion),
				"failure_reason":      gorm.Expr("CASE WHEN daily_report_retries.coverage_issue = ? OR (daily_report_retries.release_version = ? AND daily_report_retries.failure_reason <> '') THEN daily_report_retries.failure_reason ELSE ? END", true, row.ReleaseVersion, row.FailureReason),
			}),
		}).Create(&row).Error
	}
	columns := []string{"retry_at", "release_version", "coverage_issue", "candidate_rows", "failure_reason", "repair_requested_at"}
	if reason == "coverage" && (row.ReleaseVersion == monthlySourceBillingRepairVersion && kind == DailyReportBilling ||
		row.ReleaseVersion == legacyUsageCoverageRepairMeterVersion && kind == DailyReportUsage) {
		row.CoverageRepairRevision = monthlySourceCoverageRepairRevision
		columns = append(columns, "coverage_repair_revision")
	}
	return db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "start"}, {Name: "kind"}},
		DoUpdates: clause.AssignmentColumns(columns),
	}).Create(&row).Error
}

func dailyReportCoverageIssues(db *gorm.DB, kind string, start, end int64) (map[int64]bool, error) {
	var days []int64
	err := db.Model(&dailyReportRetry{}).
		Where("kind = ? AND coverage_issue = ? AND release_version = ? AND start >= ? AND start < ?", kind, true, dailyReportReleaseVersion(kind), start, end).Pluck("start", &days).Error
	out := make(map[int64]bool, len(days))
	for _, day := range days {
		out[day] = true
	}
	return out, err
}

// IsDailyReportCoverageIssue identifies a publication rejection whose affected
// date and projection were persisted by the publisher.
func IsDailyReportCoverageIssue(err error) bool {
	return errors.Is(err, errDailyReportCoverageDecreased)
}
