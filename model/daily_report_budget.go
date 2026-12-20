package model

import (
	"context"
	"errors"
	"time"
)

var ErrDailyReportResourcePressure = errors.New("daily report yielded to database pressure")

const dailyReportReadPageLimit = 128

type dailyReportWriteBudgetKey struct{}
type dailyReportLowPriorityKey struct{}
type dailyReportBatchExecutorKey struct{}
type dailyReportBatchLimitKey struct{}

type dailyReportWriteBudget struct {
	pace      func(context.Context, int) error
	rate      func() int
	pageGrant int
}

func reportWriteBudget(ctx context.Context) dailyReportWriteBudget {
	budget, _ := ctx.Value(dailyReportWriteBudgetKey{}).(dailyReportWriteBudget)
	return budget
}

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
		if FastLocalConsumptionReports {
			return min(current, 100)
		}
		if grant := reportWriteBudget(ctx).pageGrant; grant > 0 {
			return min(current, grant)
		}
		return min(current, 25)
	}
	return current
}

func dailyReportReadBatchSize(ctx context.Context, current int) int {
	if lowPriorityDailyReport(ctx) {
		return min(current, dailyReportReadPageLimit)
	}
	return current
}

func adaptiveConsumptionPageSize(rate int) int {
	switch {
	case rate >= dailyReportReadPageLimit:
		return dailyReportReadPageLimit
	case rate >= 100:
		return 100
	case rate >= 50:
		return 50
	default:
		return 25
	}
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
func WithDailyReportWorkerBudget(ctx context.Context, gate func(context.Context) error, pace func(context.Context, int) error, rate func() int) context.Context {
	ctx = context.WithValue(ctx, usageReportBatchGateKey{}, gate)
	return context.WithValue(ctx, dailyReportWriteBudgetKey{}, dailyReportWriteBudget{pace: pace, rate: rate})
}

func beforeDailyReportWrite(ctx context.Context, rows int) error {
	if pace := reportWriteBudget(ctx).pace; pace != nil {
		return pace(ctx, rows)
	}
	return usageReportBeforeBatch(ctx)
}
