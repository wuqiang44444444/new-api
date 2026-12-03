package model

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

type dailyReportCoverage struct {
	Rows     int64 `gorm:"column:source_rows"`
	Revision string
}

const dailyReportTupleRevision = "CAST(hashtext(CAST(id AS text) || ':' || CAST(xmin AS text)) AS bigint)"

type dailyReportLogBoundaryKey struct{}

func WithDailyReportLogBoundary(ctx context.Context) (context.Context, error) {
	upper, err := dailyReportLogUpperBound(ctx)
	if err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, dailyReportLogBoundaryKey{}, upper), nil
}

func dailyReportLogUpperBound(ctx context.Context) (int64, error) {
	if upper, ok := ctx.Value(dailyReportLogBoundaryKey{}).(int64); ok {
		return upper, nil
	}
	return readDailyReportLogUpperBound(ctx)
}

func readDailyReportLogUpperBound(ctx context.Context) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var row struct{ ID int64 }
	err := usageReportLogDB(ctx).WithContext(ctx).Model(&Log{}).Select("id").Order("id DESC").Limit(1).Scan(&row).Error
	return row.ID, err
}

func dailyReportLogScanCoverage(ctx context.Context, count, revision int64) dailyReportCoverage {
	coverage := dailyReportCoverage{Rows: count}
	if usageReportLogDB(ctx).Dialector.Name() == "postgres" {
		coverage.Revision = strconv.FormatInt(revision, 10)
	}
	return coverage
}

// PostgreSQL's tuple version changes on UPDATE, even when the row count
// stays the same. Scope checks to the fixed ID boundary of the current day.
func readDailyReportCoverage(ctx context.Context, query *gorm.DB) (dailyReportCoverage, error) {
	var coverage dailyReportCoverage
	columns := "COUNT(*) AS source_rows"
	if query.Dialector.Name() == "postgres" {
		columns += ", CAST(COALESCE(SUM(" + dailyReportTupleRevision + "), 0) AS text) AS revision"
	}
	err := executeObservedDailyReportBatch(ctx, dailyReportCoverageTimeout, func(ctx context.Context) error {
		return query.WithContext(ctx).Select(columns).Scan(&coverage).Error
	})
	return coverage, err
}

func dailyReportLogQuery(ctx context.Context, start, end, upper int64, types []int) *gorm.DB {
	return usageReportLogDB(ctx).Model(&Log{}).
		Where("created_at >= ? AND created_at < ? AND id <= ? AND type IN ?", start, end, upper, types)
}

func dailyReportKnownLogCleanup(ctx context.Context, db *gorm.DB, start int64) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if ShouldTrackBillingStatementRevision() {
		var partial int64
		if err := db.WithContext(ctx).Model(&BillingStatementRetention{}).
			Where("period_start = ? AND status = ?", naturalMonthStartAt(start), BillingStatementRetentionPartial).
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

var errDailyReportSourceChanged = errors.New("daily report source changed during build")
var errDailyReportCoverageDecreased = errors.New("daily report source coverage decreased")

// Dependencies are sampled with ordinary PostgreSQL reads. Filtering by
// the report's date avoids invalidating every report when unrelated traffic
// creates a task or changes a coefficient.
func dailyReportDependencies(ctx context.Context, start int64, kind string) (string, error) {
	db := usageReportMainDB(ctx)
	if db.Dialector.Name() != "postgres" {
		return "", nil
	}
	ctx = withDailyReportBatchScope(withDailyReportPhase(ctx, "dependencies"), start, kind)
	end := start + billingReportDaySeconds
	month := naturalMonthStartAt(start)
	discounts := db.Model(&ProviderChannelBillingDiscount{}).
		Where("period_start IN ?", []int64{month, previousBillingPeriodStart(month)})
	deliveries := db.Model(&TaskBillingDelivery{})
	var tasks *gorm.DB
	var queries []*gorm.DB
	if kind == DailyReportUsage {
		tasks = db.Model(&Task{}).Where("status IN ? AND finish_time >= ? AND finish_time < ?", TerminalTaskStatuses(), start, end)
		deliveries = deliveries.Where("task_row_id IN (?)", tasks.Session(&gorm.Session{}).Select("id"))
		batches := db.Model(&BatchJob{}).Where(`
			(upstream_status = 'completed' AND completed_at >= ? AND completed_at < ?) OR
			(upstream_status = 'failed' AND failed_at >= ? AND failed_at < ?) OR
			(upstream_status = 'cancelled' AND cancelled_at >= ? AND cancelled_at < ?) OR
			(upstream_status = 'expired' AND expires_at >= ? AND expires_at < ?)`,
			start, end, start, end, start, end, start, end)
		queries = append(queries, batches)
	} else {
		deliveries = deliveries.Where("created_at >= ? AND created_at < ?", start, end)
		tasks = db.Model(&Task{}).Where("id IN (?)", deliveries.Session(&gorm.Session{}).Select("task_row_id"))
	}
	queries = append(queries, tasks, deliveries, discounts)
	var revision string
	for _, query := range queries {
		if err := usageReportBeforeBatch(ctx); err != nil {
			return "", err
		}
		coverage, err := readDailyReportCoverage(ctx, query.Session(&gorm.Session{}))
		if err != nil {
			return "", err
		}
		revision += fmt.Sprintf("%d:%s;", coverage.Rows, coverage.Revision)
	}
	return revision, nil
}
