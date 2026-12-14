package service

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

func runDailyReport(ctx context.Context, task *model.SystemTask, runnerID string, gate func(context.Context) error) error {
	return runDailyReportAt(ctx, task, runnerID, gate, time.Time{})
}

func runDailyReportAt(ctx context.Context, task *model.SystemTask, runnerID string, gate func(context.Context) error, now time.Time) error {
	if err := gate(ctx); err != nil {
		if errors.Is(err, model.ErrDailyReportResourcePressure) {
			return nil
		}
		return err
	}
	if now.IsZero() {
		now = time.Now()
	}
	now = now.In(model.UsageAnalyticsZone())
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).Unix()
	probeCtx, cancelProbe := context.WithTimeout(ctx, 3*time.Second)
	if err := model.DiscoverLateBillingReportDays(probeCtx, today); err != nil {
		common.SysError("billing report late-source check failed: " + err.Error())
	}
	cancelProbe()
	replayCtx, cancelReplay := context.WithTimeout(ctx, 3*time.Second)
	_, replayErr := model.DiscoverCustomerOriginalReplayDays(replayCtx, today, now.Unix())
	cancelReplay()
	if replayErr != nil {
		common.SysError("billing original replay discovery failed: " + replayErr.Error())
	}
	selectCtx, stop := context.WithTimeout(ctx, 5*time.Second)
	start, selectedRevision, due, usageOnly, err := model.NextDailyReportDay(selectCtx, today, now.Unix())
	stop()
	if err != nil {
		return err
	}
	if !due {
		return nil
	}
	if err := gate(ctx); err != nil {
		if errors.Is(err, model.ErrDailyReportResourcePressure) {
			return nil
		}
		return err
	}
	observeDailyReportBacklog(ctx, start)
	ctx = model.WithDailyReportRunObservation(ctx, task.TaskID, runnerID, start)
	buildCtx := model.StageDailyReport(ctx)
	var revisions map[int64]model.DailyReportRebuildRevision
	scopeCtx, cancelScope := context.WithTimeout(buildCtx, 5*time.Second)
	scopes, err := model.DailyReportScopes(scopeCtx, start, today, now.Unix(), usageOnly)
	if err == nil {
		revisions, err = model.DailyReportRebuildRevisions(scopeCtx, scopes)
	}
	cancelScope()
	if err == nil && (len(scopes) == 0 ||
		selectedRevision != revisions[start].RequestedAt) {
		// A changed request needs scope selection again.
		return nil
	}
	if err == nil {
		buildCtx, err = model.WithDailyReportLogBoundary(buildCtx)
	}
	if err == nil {
		buildCtx = model.WithDailyReportRebuildRevisions(buildCtx, revisions)
		buildCtx = model.WithScheduledReportRechecks(buildCtx)
		buildCtx, err = model.WithInitialReportBoundary(buildCtx, scopes, start)
	}
	if err == nil && revisions[start].RepairKind != "" {
		var ready bool
		buildCtx, ready, err = model.PrepareDailyReportRepair(buildCtx, start, revisions[start])
		if err == nil && !ready {
			return nil
		}
	}
	if err == nil && revisions[start].RepairKind == "" {
		buildCtx, err = model.PrepareDailyReportRestoration(buildCtx, start, scopes, explainDailyReport)
	}
	if err == nil {
		// DailyReportScopes orders all projections of each date together.
		for remaining := scopes; len(remaining) > 0; {
			day := remaining[0].Start
			end := 1
			for end < len(remaining) && remaining[end].Start == day {
				end++
			}
			err = prepareDailyReportsForDate(buildCtx, remaining[:end], task, runnerID, gate, revisions[day].RequestedAt)
			if err != nil {
				break
			}
			remaining = remaining[end:]
		}
	}
	if err == nil {
		err = gate(ctx)
		if err == nil {
			publication := context.WithValue(buildCtx, dailyReportResumableWorkKey{}, true)
			err = model.PublishScheduledDailyReport(publication, scopes, task.TaskID, runnerID, start, revisions)
		}
	}
	if err != nil {
		if model.IsDailyReportCoverageIssue(err) {
			// Preflight or publication already recorded the exact projection.
			if errors.Is(err, model.ErrDailyReportDeferred) {
				return nil
			}
			return err
		}
		waitCtx, cancel := context.WithTimeout(context.WithoutCancel(buildCtx), 3*time.Second)
		defer cancel()
		if len(scopes) == 0 {
			scopes = []model.DailyReportScope{{Start: start, Kind: model.DailyReportUsage}}
			if !usageOnly {
				scopes = append(scopes, model.DailyReportScope{Start: start, Kind: model.DailyReportBilling})
			}
		}
		for _, scope := range scopes {
			// A related manual request must remain runnable. Missing-source
			// errors also wrap ErrDailyReportDeferred and have their own policy.
			if err == model.ErrDailyReportDeferred && scope.Start != start {
				continue
			}
			if deferErr := model.DeferDailyReportDate(waitCtx, scope.Start, scope.Kind, err); deferErr != nil {
				common.SysError("daily report retry could not be recorded: " + deferErr.Error())
			}
		}
		if errors.Is(err, model.ErrDailyReportDeferred) || errors.Is(err, model.ErrDailyReportResourcePressure) {
			return nil
		}
		return err
	}
	return nil
}

func prepareDailyReportsForDate(ctx context.Context, scopes []model.DailyReportScope, task *model.SystemTask, runnerID string, gate func(context.Context) error, requestedAt int64) error {
	if err := gate(ctx); err != nil {
		return err
	}
	probeCtx, cancel := context.WithTimeout(ctx, 8*time.Minute)
	ready, err := model.DailyReportStagesReady(probeCtx, scopes, requestedAt)
	cancel()
	if err != nil {
		return err
	}
	for i, scope := range scopes {
		if !ready[i] {
			if err := prepareDailyReport(ctx, scope, task, runnerID, gate); err != nil {
				return err
			}
		}
	}
	return nil
}

func prepareDailyReport(ctx context.Context, scope model.DailyReportScope, task *model.SystemTask, runnerID string, gate func(context.Context) error) error {
	if err := gate(ctx); err != nil {
		return err
	}
	probeCtx, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	if migrated, err := model.MigrateHistoricalDailyReport(probeCtx, scope, task.TaskID, runnerID); migrated || err != nil {
		return err
	}
	if err := model.CheckMissingDailyReportSource(probeCtx, scope); err != nil {
		return err
	}
	cancel()
	ctx = context.WithValue(ctx, dailyReportResumableWorkKey{}, true)
	if scope.Kind == model.DailyReportUsage {
		date := time.Unix(scope.Start, 0).In(model.UsageAnalyticsZone()).Format(time.DateOnly)
		return model.BuildUsageReportDay(ctx, date, task.TaskID, runnerID, gate)
	}
	return model.BuildBillingReportDay(ctx, scope.Start, task.TaskID, runnerID, gate, explainDailyReport)
}

func explainDailyReport(log *model.Log, row *model.CustomerExportRow) {
	attachCustomerExportBillingExplanation(log, row, common.QuotaPerUnit)
}
