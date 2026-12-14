package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
)

// Comparison keeps its own lease across startup handoff and regular reporting.
// This worker never confirms statements or changes customer funds.
type billingComparisonHandler struct{ usageReportHandler }

func init() { RegisterSystemTaskHandler(billingComparisonHandler{}) }

func (billingComparisonHandler) Type() string { return model.BillingComparisonTaskType }
func (h billingComparisonHandler) Enabled() bool {
	return model.BillingStatementVersionTopologyOK() && h.usageReportHandler.Enabled()
}

// Keep an interrupted scan from starting over every minute. Use the
// durable scheduler result so other instances respect the same cooldown.
func comparisonCoolingDown(latest *model.SystemTask, now int64) bool {
	if latest.Type != model.BillingComparisonTaskType || now-latest.UpdatedAt >= 300 {
		return false
	}
	var result model.BillingComparisonTaskResult
	return common.UnmarshalJsonStr(latest.Result, &result) == nil && (result.Outcome == model.ComparisonDeferred || result.Outcome == model.ComparisonFailed)
}

func (h billingComparisonHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	started := time.Now()
	result := model.BillingComparisonTaskResult{Outcome: model.ComparisonInactive}
	status, message := model.SystemTaskStatusSucceeded, ""
	if h.Enabled() {
		err := runBillingComparisonPass(ctx, task, runnerID, &result)
		switch {
		case errors.Is(err, model.ErrSystemTaskLockLost):
			logSystemTaskLockError(ctx, task, err)
			return
		case errors.Is(err, model.ErrDailyReportResourcePressure):
			// Scheduling succeeded. No evidence is inferred from this status.
			result.Outcome = model.ComparisonDeferred
		case err != nil:
			logger.LogWarn(ctx, "billing day comparison could not be completed")
			result.Outcome = model.ComparisonFailed
			status, message = model.SystemTaskStatusFailed, "billing day comparison could not be completed"
		}
	}
	result.ElapsedMS = time.Since(started).Milliseconds()
	if err := model.FinishSystemTask(task.TaskID, runnerID, status, result, message); err != nil {
		logSystemTaskLockError(ctx, task, err)
	}
}

func runBillingComparisonPass(ctx context.Context, task *model.SystemTask, runnerID string, result *model.BillingComparisonTaskResult) error {
	source, closeSource, err := model.OpenUsageReportSource(ctx)
	if err != nil {
		return err
	}
	defer closeSource()
	budget, err := newDailyReportBudget(source)
	if err != nil {
		return err
	}
	defer budget.finish()
	source = model.WithLowPriorityDailyReport(budget.withWorkerContext(source))
	source = model.WithBillingComparisonMetrics(source, &result.BillingComparisonMetrics)
	if os.Getenv("BILLING_MONTH_MIGRATION") == "1" {
		var last time.Time
		if err := ensureScheduledBillingMonths(source, budget, task.TaskID, runnerID, func(phase string, value any) {
			if phase == "checked" && time.Since(last) < 30*time.Second {
				return
			}
			last = time.Now()
			logger.LogInfo(ctx, fmt.Sprintf("billing monthly migration %s %v", phase, value))
		}); err != nil {
			logger.LogWarn(ctx, "billing monthly migration deferred before comparison")
			return err
		}
	}
	if model.BillingStatementsPaused() {
		if err := model.CompleteStatementHandoff(source, task.TaskID, runnerID); err != nil {
			return err
		}
	}
	// Local backups often end before the scheduler's current day. Traverse
	// empty dates in a bounded burst, still acquiring a new snapshot and
	// verifying ownership per pass. Deployed builds always run one pass.
	local := skipDailyReportResourceBudget()
	deadline := time.Now().Add(systemTaskSchedulerInterval)
	for {
		outcome, err := model.RunBillingComparison(source, task.TaskID, runnerID, attachCustomerExportBillingExplanation)
		if err != nil {
			return err
		}
		if result.Saved == 0 {
			result.Outcome = outcome
		}
		switch outcome {
		case model.ComparisonSaved, model.ComparisonEmpty, model.ComparisonDraft:
			result.Saved++
			result.Outcome = outcome
		}
		if outcome != model.ComparisonEmpty || !local || time.Now().After(deadline) {
			return nil
		}
	}
}

// Wait for calibration outside a transaction. On real pressure, hand the
// committed cursor back to the next scheduled attempt.
func ensureScheduledBillingMonths(ctx context.Context, b *dailyReportBudget, task, runner string, progress func(string, any)) error {
	work, err := monthMaintenanceBudget(ctx, b)
	if err != nil {
		return err
	}
	return model.EnsureBillingMonths(work, task, runner, progress)
}

func monthMaintenanceBudget(ctx context.Context, b *dailyReportBudget) (context.Context, error) {
	admit := func(ctx context.Context, wait time.Duration) error {
		limit := time.Now().Add(wait)
		for {
			err := b.validationGate(ctx)
			if !errors.Is(err, model.ErrDailyReportResourcePressure) || !time.Now().Before(limit) {
				return err
			}
			if err := waitDailyReportBudget(ctx, reportObservationInterval); err != nil {
				return err
			}
		}
	}
	// Initial calibration may coincide with live settlement traffic.
	// No slot, snapshot or DDL lock has been acquired: allow another
	// recovery window, still requiring consecutive healthy samples.
	if err := admit(ctx, 4*reportRecoveryWait); err != nil {
		return ctx, err
	}
	work := model.WithDailyReportBatchExecutor(ctx, func(c context.Context, _ bool, run func(context.Context) error) error {
		for {
			err := executeSharedReportBatchWithin(c, b.validationGate, 2*time.Second, run)
			if !errors.Is(err, errReportBatchDeferred) {
				return err
			}
			if b.pressure || b.calibrating {
				if err := admit(c, 2*reportRecoveryWait); err != nil {
					return err
				}
				continue
			}
			if err := waitDailyReportBudget(c, 100*time.Millisecond); err != nil {
				return err
			}
		}
	})
	return work, nil
}
