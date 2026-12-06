package model

import (
	"context"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
)

type dailyReportRunObservationKey struct{}
type dailyReportPhaseKey struct{}
type dailyReportBatchScopeKey struct{}
type dailyReportBatchPartKey struct{}

type dailyReportRunObservation struct {
	taskID   string
	runnerID string
	start    int64
}

// WithDailyReportRunObservation attributes database work to its scheduled run.
func WithDailyReportRunObservation(ctx context.Context, taskID, runnerID string, start int64) context.Context {
	return context.WithValue(ctx, dailyReportRunObservationKey{}, dailyReportRunObservation{taskID, runnerID, start})
}

func withDailyReportPhase(ctx context.Context, phase string) context.Context {
	return context.WithValue(ctx, dailyReportPhaseKey{}, phase)
}

func withDailyReportBatchScope(ctx context.Context, start int64, kind string) context.Context {
	return context.WithValue(ctx, dailyReportBatchScopeKey{}, DailyReportScope{Start: start, Kind: kind})
}

func executeObservedDailyReportBatch(ctx context.Context, limit time.Duration, run func(context.Context) error) error {
	started := time.Now()
	var sqlStarted time.Time
	var slotWait, sqlElapsed, sqlBudget time.Duration
	ctx = context.WithValue(ctx, dailyReportBatchLimitKey{}, limit)
	err := executeDailyReportBatch(ctx, func(ctx context.Context) error {
		sqlCtx, cancel := context.WithTimeout(ctx, limit)
		defer cancel()
		sqlStarted = time.Now()
		slotWait = sqlStarted.Sub(started)
		deadline, _ := sqlCtx.Deadline()
		sqlBudget = max(0, deadline.Sub(sqlStarted))
		err := run(sqlCtx)
		sqlElapsed = time.Since(sqlStarted)
		return err
	})
	observation, ok := ctx.Value(dailyReportRunObservationKey{}).(dailyReportRunObservation)
	if !ok {
		return err
	}
	if err == nil && sqlElapsed < (limit*4/5) && slotWait < limit {
		return nil
	}
	phase, ok := ctx.Value(dailyReportPhaseKey{}).(string)
	if !ok {
		phase = "source_coverage"
	}
	scope, ok := ctx.Value(dailyReportBatchScopeKey{}).(DailyReportScope)
	if !ok {
		return err
	}
	reason := "slow"
	if err != nil {
		reason, _ = dailyReportRetryPolicy(err)
	}
	if sqlStarted.IsZero() {
		slotWait = time.Since(started)
	}
	zone := UsageAnalyticsZone()
	part, _ := ctx.Value(dailyReportBatchPartKey{}).(int)
	common.SysLog(fmt.Sprintf("daily report batch task_id=%s phase=%s main_date=%s batch_date=%s projections=%s reason=%s slot_wait_ms=%d sql_attempted=%t sql_elapsed_ms=%d sql_budget_ms=%d batch_limit_ms=%d batch_part=%d",
		observation.taskID, phase, time.Unix(observation.start, 0).In(zone).Format(time.DateOnly), time.Unix(scope.Start, 0).In(zone).Format(time.DateOnly),
		scope.Kind, reason, slotWait.Milliseconds(), !sqlStarted.IsZero(), sqlElapsed.Milliseconds(), sqlBudget.Milliseconds(), limit.Milliseconds(), part))
	return err
}

func logDailyReportPhase(ctx context.Context, start int64, phase string, began time.Time, rows int64) {
	run, ok := ctx.Value(dailyReportRunObservationKey{}).(dailyReportRunObservation)
	if !ok {
		return
	}
	common.SysLog(fmt.Sprintf("daily report progress task_id=%s date=%s phase=%s rows=%d elapsed_ms=%d", run.taskID, time.Unix(start, 0).In(UsageAnalyticsZone()).Format(time.DateOnly), phase, rows, time.Since(began).Milliseconds()))
}
