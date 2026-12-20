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
func (usageReportHandler) Interval() time.Duration {
	if model.FastLocalConsumptionReports {
		return 0
	}
	return 30 * time.Second
}
func (usageReportHandler) NewPayload() any { return nil }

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
	defer budget.finish()
	work := model.WithLowPriorityDailyReport(budget.withWorkerContext(context.WithValue(sourceCtx, dailyReportResumableWorkKey{}, true)))
	err = model.RunConsumptionPass(work, task.TaskID, runnerID, common.GetTimestamp(), systemTaskSchedulerInterval)
	if err != nil && !errors.Is(err, model.ErrDailyReportResourcePressure) && !errors.Is(err, model.ErrDailyReportDeferred) {
		failSystemTask(task, runnerID, err)
		return
	}
	if err := model.FinishSystemTask(task.TaskID, runnerID, model.SystemTaskStatusSucceeded, nil, ""); err != nil {
		logSystemTaskLockError(parent, task, err)
	}
}
