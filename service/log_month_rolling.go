package service

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
)

type logMonthHandler struct{}

func init()                                     { RegisterSystemTaskHandler(logMonthHandler{}) }
func (logMonthHandler) Type() string            { return "log_month_maintenance" }
func (logMonthHandler) Interval() time.Duration { return 6 * time.Hour }
func (logMonthHandler) NewPayload() any         { return nil }
func (logMonthHandler) Enabled() bool {
	return model.DB != nil && model.DB == model.LOG_DB && common.UsingLogDatabase(common.DatabaseTypePostgreSQL)
}

func (h logMonthHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	var coverage model.LogMonthCoverage
	var err error
	if h.Enabled() {
		work, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		coverage, err = prebuildLogMonths(work, time.Now())
	}
	status, message := model.SystemTaskStatusSucceeded, ""
	if err != nil {
		status, message = model.SystemTaskStatusFailed, "monthly partition coverage requires retry or offline review"
		logger.LogWarn(ctx, message)
	}
	if err := model.FinishSystemTask(task.TaskID, runnerID, status, coverage, message); err != nil {
		logSystemTaskLockError(ctx, task, err)
	}
}

func prebuildLogMonths(ctx context.Context, now time.Time) (model.LogMonthCoverage, error) {
	source, closeSource, err := model.OpenUsageReportSource(ctx)
	if err != nil {
		return model.LogMonthCoverage{}, err
	}
	defer closeSource()
	budget, err := newDailyReportBudget(source)
	if err != nil {
		return model.LogMonthCoverage{}, err
	}
	defer budget.finish()
	work := model.WithLowPriorityDailyReport(budget.withWorkerContext(source))
	if err := budget.gate(work); err != nil {
		return model.LogMonthCoverage{}, err
	}
	// A steady stream of requests is normal. Give a stale or reduced
	// sample a fresh observation outside the slot, never require zero QPS.
	observed := budget.admission(work)
	for n := 0; n < 3 && (observed.pressure == reportReduce || observed.cleanupBurst); n++ {
		if observed.pressure == reportPause {
			return model.LogMonthCoverage{}, model.ErrDailyReportResourcePressure
		}
		if err := waitDailyReportBudget(work, reportObservationInterval); err != nil {
			return model.LogMonthCoverage{}, err
		}
		observed = budget.admission(work)
	}
	baseline := common.CurrentReportForeground()
	admit := func() bool {
		if observed.pressure != reportHealthy || observed.cleanupBurst || time.Since(observed.at) > 2*reportObservationInterval {
			return false
		}
		live := common.CurrentReportForeground()
		for _, op := range []common.ReportForegroundOperation{common.ReportForegroundLog, common.ReportForegroundSettlement} {
			if live.Operations[op].Failed != baseline.Operations[op].Failed {
				return false
			}
		}
		return true
	}
	logs, err := model.PrebuildLogMonths(work, now, admit)
	if err != nil && !errors.Is(err, model.ErrLogMonthGate) {
		return logs, err
	}
	if billingErr := model.PrebuildBillingMonths(work, now, admit); billingErr != nil {
		return logs, billingErr
	}
	if err == nil && logs.Managed {
		sample, stop := context.WithTimeout(work, 2*time.Second)
		defer stop()
		logs.Storage, err = model.InspectMonthStorage(sample, nil)
	}
	return logs, err
}
