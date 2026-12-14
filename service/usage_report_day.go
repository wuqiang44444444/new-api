package service

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

type usageReportHandler struct{}

func (usageReportHandler) Type() string { return model.UsageReportTaskType }
func (usageReportHandler) Enabled() bool {
	return model.DailyReportSourceSupported()
}
func (usageReportHandler) Interval() time.Duration { return time.Minute }
func (usageReportHandler) NewPayload() any         { return nil }

func init() {
	RegisterSystemTaskHandler(usageReportHandler{})
}

func (handler usageReportHandler) Run(parent context.Context, task *model.SystemTask, runnerID string) {
	if model.BillingStatementsPaused() {
		return
	}
	if !handler.Enabled() {
		_ = model.FinishSystemTask(task.TaskID, runnerID, model.SystemTaskStatusSucceeded, nil, "")
		return
	}
	// Bound the lifetime of parked in-process aggregates. Individual
	// statements and admission windows have their own, much shorter limits.
	ctx, cancel := context.WithTimeout(parent, 24*time.Hour)
	defer cancel()
	sourceCtx, closeSource, err := model.OpenUsageReportSource(ctx)
	if err != nil {
		failSystemTask(task, runnerID, err)
		return
	}
	defer closeSource()
	budget, err := newDailyReportBudget(sourceCtx)
	if err != nil {
		failSystemTask(task, runnerID, err)
		return
	}
	gate := budget.gate
	sourceCtx = budget.withWorkerContext(sourceCtx)
	// The scheduled batch profile also enables checkpoints and the final source recheck.
	sourceCtx = model.WithLowPriorityDailyReport(sourceCtx)
	windowFull, err := runScheduledDailyReportPass(sourceCtx, task, runnerID, gate)
	budget.finish()
	if err != nil {
		failSystemTask(task, runnerID, err)
		return
	}
	if err := budget.finishBillingReportPass(sourceCtx, task, runnerID, windowFull); err != nil {
		logSystemTaskLockError(parent, task, err)
	}
}

// Only the current owner may hand off. If enqueueing is interrupted, the
// ordinary scheduler will pick up the next pass after its regular interval.
func (b *dailyReportBudget) finishBillingReportPass(ctx context.Context, task *model.SystemTask, runnerID string, windowFull bool) error {
	again := windowFull && b.canContinueBillingCleanup(ctx)
	if err := model.FinishSystemTask(task.TaskID, runnerID, model.SystemTaskStatusSucceeded, nil, ""); err != nil {
		return err
	}
	if again && ctx.Err() == nil {
		_, _, err := EnqueueSystemTask(model.UsageReportTaskType, nil)
		return err
	}
	return nil
}

func runScheduledDailyReportPass(sourceCtx context.Context, task *model.SystemTask, runnerID string, gate func(context.Context) error) (bool, error) {
	// Eligibility and selection share a cutoff even if admission waits.
	selectionTime := time.Now()
	repairReady, err := model.ResumeDailyReportCoverageRepairs(sourceCtx, selectionTime, task.TaskID, runnerID)
	if err != nil {
		return false, err
	}
	if repairReady {
		return false, runDailyReportAt(sourceCtx, task, runnerID, gate, selectionTime)
	}
	now := common.GetTimestamp()
	cleanupSource := context.WithValue(sourceCtx, dailyReportCleanupWorkKey{}, true)
	// Budget 3 seconds for billing cleanup before the report run and 57 after.
	// The report run itself uses separate deadlines.
	const beforeBuild = 3 * time.Second
	billingCleanup := model.WithDailyReportRunObservation(cleanupSource, task.TaskID, runnerID, 0)
	first, stop := context.WithTimeout(billingCleanup, beforeBuild)
	_, err = pruneBillingReportBacklog(first, now, gate)
	stop()
	if err != nil && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, model.ErrDailyReportResourcePressure) {
		common.SysError("daily report cleanup failed: billing: " + err.Error())
	}
	reportErr := runDailyReportAt(sourceCtx, task, runnerID, gate, selectionTime)
	if err := gate(cleanupSource); err == nil {
		pruneCtx, stopPrune := context.WithTimeout(cleanupSource, 3*time.Second)
		_, err := model.PruneUsageReportRows(pruneCtx, common.GetTimestamp())
		stopPrune()
		if err != nil && !errors.Is(err, model.ErrDailyReportResourcePressure) {
			common.SysError("daily report cleanup failed: usage: " + err.Error())
		}
	}
	remaining, stopRemaining := context.WithTimeout(billingCleanup, usageReportHandler{}.Interval()-beforeBuild)
	advanced, err := pruneBillingReportBacklog(remaining, common.GetTimestamp(), gate)
	windowFull := advanced && errors.Is(err, context.DeadlineExceeded) && remaining.Err() == context.DeadlineExceeded && sourceCtx.Err() == nil
	stopRemaining()
	if err != nil && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, model.ErrDailyReportResourcePressure) {
		common.SysError("daily report cleanup failed: billing: " + err.Error())
	}
	if err := gate(cleanupSource); err == nil {
		pruneCtx, cancel := context.WithTimeout(cleanupSource, 3*time.Second)
		if err := model.PruneDailyReportExportReferences(pruneCtx); err != nil {
			if !errors.Is(err, model.ErrDailyReportResourcePressure) {
				common.SysError("report export reference cleanup failed: " + err.Error())
			}
		}
		cancel()
	}
	return windowFull, reportErr
}

// Spend at most one scheduler interval on retired billing data. Keep each
// batch independently cancellable and recheck foreground load between commits.
func pruneBillingReportBacklog(parent context.Context, now int64, gate func(context.Context) error) (bool, error) {
	ctx := context.WithValue(parent, billingReportCleanupWorkKey{}, true)
	advanced := false
	for ctx.Err() == nil {
		var progress bool
		err := gate(ctx)
		if err == nil {
			progress, err = model.PruneBillingReportGenerations(ctx, now)
			advanced = advanced || (err == nil && progress)
		}
		if errors.Is(err, model.ErrDailyReportResourcePressure) {
			if waitDailyReportBudget(ctx, reportObservationInterval) != nil {
				return advanced, parent.Err()
			}
			continue
		}
		if ctx.Err() != nil && (err == nil || errors.Is(err, ctx.Err()) || errors.Is(err, sql.ErrTxDone)) {
			return advanced, parent.Err()
		}
		if err != nil || !progress {
			return advanced, err
		}
	}
	return advanced, parent.Err()
}
