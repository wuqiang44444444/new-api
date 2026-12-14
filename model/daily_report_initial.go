package model

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// Only a joint automatic first publication may leave independent late
// charges for review. On takeover both projections keep the same boundary.
type initialReportBoundaryKey struct{}

func WithInitialReportBoundary(ctx context.Context, scopes []DailyReportScope, start int64) (context.Context, error) {
	if !lowPriorityDailyReport(ctx) || len(scopes) != 2 || scopes[0].Start != start || scopes[1].Start != start || dailyReportRequestRevision(ctx, start) != 0 || rechecksFor(ctx, start) == nil {
		return ctx, nil
	}
	db := usageReportMainDB(ctx).WithContext(ctx)
	var count int64
	if err := db.Model(&billingReportHead{}).Where("start=?", start).Count(&count).Error; err != nil || count > 0 {
		return ctx, err
	}
	if err := db.Model(&usageReportDay{}).Where("start=?", start).Count(&count).Error; err != nil || count > 0 {
		return ctx, err
	}
	upper, err := dailyReportLogUpperBound(ctx)
	if err != nil {
		return ctx, err
	}
	latest := upper
	var stages []dailyReportStage
	if err := db.Where("start=?", start).Find(&stages).Error; err != nil {
		return ctx, err
	}
	for _, s := range stages {
		if !s.matchesRequest(0) || s.Previous != "" || s.HistoricalSource != "" || s.UpperLogID > upper || s.AsOf < start+86400+dailyReportCloseDelay {
			return ctx, nil
		}
		upper = s.UpperLogID
	}
	if latest > upper {
		_, eligible, err := ordinaryInitialArrivals(ctx, dailyReportLogWindow{start, upper}, latest)
		if err != nil || !eligible {
			return ctx, err
		}
	}
	ctx = context.WithValue(ctx, dailyReportLogBoundaryKey{}, upper)
	return context.WithValue(ctx, initialReportBoundaryKey{}, dailyReportLogWindow{start, upper}), nil
}

// Validate only the tail; final coverage still rechecks every row inside
// the boundary. An ambiguous tail restores the strict publication check.
func ordinaryInitialArrivals(ctx context.Context, window dailyReportLogWindow, upper int64) (added, safe bool, err error) {
	const limit = 128
	cursor := window.upper
	for {
		if err := usageReportBeforeBatch(ctx); err != nil {
			return false, false, err
		}
		var logs []Log
		err = executeObservedDailyReportBatch(ctx, 2*time.Second, func(batch context.Context) error {
			return dailyReportLogQuery(batch, window.start, window.start+86400, upper, dailyReportLogTypes(DailyReportUsage)).WithContext(batch).Select("id", "type", "user_id", "quota", "request_id", "other").Where("id>?", cursor).Order("id").Limit(limit).Find(&logs).Error
		})
		if err != nil {
			return false, false, err
		}
		for _, l := range logs {
			if l.Type != LogTypeConsume || l.UserId <= 0 || l.Quota < 0 || strings.HasPrefix(l.RequestId, "task-billing:") {
				return false, false, nil
			}
			if l.Other != "" {
				var info struct {
					TaskID string `json:"task_id"`
					IsTask bool   `json:"is_task"`
					Event  string `json:"task_billing_event"`
				}
				if common.UnmarshalJsonStr(l.Other, &info) != nil || info.IsTask || info.TaskID != "" || info.Event != "" {
					return false, false, nil
				}
			}
			cursor = int64(l.Id)
		}
		if len(logs) < limit {
			return cursor != window.upper, true, nil
		}
	}
}

// A historical hole is not evidence of a zero bill. Existing heads use
// the stronger frozen-coverage checks in migration and recheck instead.
var errMissingReportSource = fmt.Errorf("missing historical report source: %w", ErrDailyReportDeferred)

func CheckMissingDailyReportSource(ctx context.Context, scope DailyReportScope) error {
	if time.Now().Unix() < reportReviewAt(scope.Start) || !dailyReportStageOnly(ctx) {
		return nil
	}
	db := usageReportMainDB(ctx).WithContext(ctx)
	var table any = &billingReportHead{}
	if scope.Kind == DailyReportUsage {
		table = &usageReportDay{}
	}
	var count int64
	if err := db.Model(table).Where("start=?", scope.Start).Count(&count).Error; err != nil || count != 0 {
		return err
	}
	cleaned, err := dailyReportKnownLogCleanup(ctx, db, scope.Start)
	if err != nil {
		return err
	}
	if cleaned {
		return errMissingReportSource
	}
	upper, err := dailyReportLogUpperBound(ctx)
	if err != nil {
		return err
	}
	var first int64
	if err := usageReportBeforeBatch(ctx); err != nil {
		return err
	}
	err = executeObservedDailyReportBatch(ctx, 2*time.Second, func(read context.Context) error {
		return dailyReportLogQuery(read, scope.Start, scope.Start+billingReportDaySeconds, upper, dailyReportLogTypes(scope.Kind)).WithContext(read).Select("id").Limit(1).Scan(&first).Error
	})
	if err != nil {
		return err
	}
	if first == 0 && scope.Kind == DailyReportUsage {
		// Cross-day refunds contribute to the completion day through the task.
		if err := db.Model(&Task{}).Select("id").Where("finish_time>=? AND finish_time<? AND status IN ?", scope.Start, scope.Start+86400, TerminalTaskStatuses()).Limit(1).Scan(&first).Error; err != nil {
			return err
		}
	}
	if first == 0 {
		return errMissingReportSource
	}
	if scope.Kind == DailyReportBilling {
		if err := db.Model(&billingReviewGuard{}).Where("start=?", scope.Start).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return recordDailyReportCoverageIssue(ctx, dailyReportStage{Start: scope.Start, Kind: scope.Kind}, errBillingReviewConflict)
		}
	}
	return nil
}
