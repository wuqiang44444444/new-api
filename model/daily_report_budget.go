package model

import (
	"context"
	"errors"
	"time"
)

var ErrDailyReportResourcePressure = errors.New("daily report yielded to database pressure")

type dailyReportWriteBudgetKey struct{}
type dailyReportLowPriorityKey struct{}
type dailyReportBatchExecutorKey struct{}
type dailyReportBatchLimitKey struct{}

// WithDailyReportBatchExecutor applies the same database execution slot to
// coverage queries and candidate writes. Admission runs before acquiring it.
func WithDailyReportBatchExecutor(ctx context.Context, execute func(context.Context, func(context.Context) error) error) context.Context {
	return context.WithValue(ctx, dailyReportBatchExecutorKey{}, execute)
}

// DailyReportBatchLimit returns the statement limit for a batch with an
// explicit deadline. Other batches use their executor's default.
func DailyReportBatchLimit(ctx context.Context) time.Duration {
	limit, _ := ctx.Value(dailyReportBatchLimitKey{}).(time.Duration)
	return limit
}

func executeDailyReportBatch(ctx context.Context, run func(context.Context) error) error {
	if execute, ok := ctx.Value(dailyReportBatchExecutorKey{}).(func(context.Context, func(context.Context) error) error); ok {
		return execute(ctx, run)
	}
	return run(ctx)
}

// WithLowPriorityDailyReport applies the scheduled worker's small-batch limits.
func WithLowPriorityDailyReport(ctx context.Context) context.Context {
	return context.WithValue(ctx, dailyReportLowPriorityKey{}, true)
}

func lowPriorityDailyReport(ctx context.Context) bool {
	lowPriority, _ := ctx.Value(dailyReportLowPriorityKey{}).(bool)
	return lowPriority
}

func dailyReportWriteBatchSize(ctx context.Context, current int) int {
	if lowPriorityDailyReport(ctx) {
		return min(current, 25)
	}
	return current
}

func dailyReportReadBatchSize(ctx context.Context, current int) int {
	if lowPriorityDailyReport(ctx) {
		return min(current, 128)
	}
	return current
}

func dailyReportBatchTimeout(ctx context.Context) time.Duration {
	if lowPriorityDailyReport(ctx) {
		return 2 * time.Second
	}
	return 5 * time.Second
}

func withDailyReportReadDeadline(ctx context.Context) (context.Context, context.CancelFunc) {
	if lowPriorityDailyReport(ctx) {
		return context.WithTimeout(ctx, dailyReportBatchTimeout(ctx))
	}
	return ctx, func() {}
}

// WithDailyReportWorkerBudget installs the same worker budget across all
// projections and retries within one task. It never runs on request writes.
func WithDailyReportWorkerBudget(ctx context.Context, gate func(context.Context) error, pace func(context.Context, int) error) context.Context {
	ctx = context.WithValue(ctx, usageReportBatchGateKey{}, gate)
	return context.WithValue(ctx, dailyReportWriteBudgetKey{}, pace)
}

func beforeDailyReportWrite(ctx context.Context, rows int) error {
	if pace, ok := ctx.Value(dailyReportWriteBudgetKey{}).(func(context.Context, int) error); ok && pace != nil {
		return pace(ctx, rows)
	}
	return usageReportBeforeBatch(ctx)
}
