package service

import (
	"context"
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
	gate := context.Context.Err
	if !skipDailyReportResourceBudget() {
		budget, err := newDailyReportBudget(sourceCtx)
		if err != nil {
			failSystemTask(task, runnerID, err)
			return
		}
		gate = budget.gate
		sourceCtx = model.WithDailyReportWorkerBudget(sourceCtx, gate, budget.pace)
		sourceCtx = model.WithDailyReportValidationGate(sourceCtx, budget.validationGate)
		sourceCtx = model.WithDailyReportBatchExecutor(sourceCtx, budget.execute)
	}
	// The scheduled batch profile also enables checkpoints and the final source recheck.
	sourceCtx = model.WithLowPriorityDailyReport(sourceCtx)
	if err := runScheduledDailyReportPass(sourceCtx, task, runnerID, gate); err != nil {
		failSystemTask(task, runnerID, err)
		return
	}
	if err := model.FinishSystemTask(task.TaskID, runnerID, model.SystemTaskStatusSucceeded, nil, ""); err != nil {
		logSystemTaskLockError(parent, task, err)
	}
}

func runScheduledDailyReportPass(sourceCtx context.Context, task *model.SystemTask, runnerID string, gate func(context.Context) error) error {
	// Eligibility and selection share a cutoff even if admission waits.
	selectionTime := time.Now()
	repairReady, err := model.ResumeLegacyUsageCoverageRetries(sourceCtx, selectionTime, task.TaskID, runnerID)
	if err != nil {
		return err
	}
	reportErr := runDailyReportAt(sourceCtx, task, runnerID, gate, selectionTime)
	if repairReady {
		return reportErr
	}
	now := common.GetTimestamp()
	// Admission may wait for calibration before a pass. Once the pass starts,
	// its short deadline is for cleanup work; a new calibration defers it.
	cleanupSource := context.WithValue(sourceCtx, dailyReportCleanupWorkKey{}, true)
	for _, phase := range []struct {
		name string
		run  func(context.Context, int64) (bool, error)
	}{
		{"usage", model.PruneUsageReportRows},
		{"billing", model.PruneBillingReportGenerations},
	} {
		if err := gate(cleanupSource); err != nil {
			break
		}
		pruneCtx, stopPrune := context.WithTimeout(cleanupSource, 3*time.Second)
		_, err := phase.run(pruneCtx, now)
		stopPrune()
		if err == nil {
			continue
		}
		if !errors.Is(err, model.ErrDailyReportResourcePressure) {
			common.SysError("daily report cleanup failed: " + phase.name + ": " + err.Error())
		}
		break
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
	return reportErr
}
