package model

import (
	"context"
	"errors"
	"sort"
	"time"

	"gorm.io/gorm"
)

var ErrDailyReportDeferred = errors.New("daily report is waiting for a related date")

// Durable task deliveries give both the occurrence day and the task's
// completion day. A related projection can in turn include another refund.
func DailyReportScopes(ctx context.Context, start, today, now int64, usageOnly bool) ([]DailyReportScope, error) {
	db := usageReportMainDB(ctx).WithContext(ctx)
	retryUsage, err := dailyReportRetryDates(ctx, DailyReportUsage, now)
	if err != nil {
		return nil, err
	}
	retryBilling, err := dailyReportRetryDates(ctx, DailyReportBilling, now)
	if err != nil {
		return nil, err
	}
	set := map[DailyReportScope]bool{{Start: start, Kind: DailyReportUsage}: true}
	var automatic billingReportRebuild
	if err := db.Where("start = ?", start).Limit(1).Find(&automatic).Error; err != nil {
		return nil, err
	}
	restoring := false
	manual := automatic.RepairKind == "" && !automatic.SourceCheck && automatic.OriginalReplayVersion == 0 && automatic.RequestedAt > 0
	if manual {
		// A waiting automatic request yielded to this manual run. Its
		// related-day delay must not block the same group in reverse.
		var waiting []dailyReportRetry
		if err := db.Select("start", "kind").Where("start <> ? AND failure_reason = ? AND coverage_issue = ? AND retry_at > ?", start, "related_day", false, now).Find(&waiting).Error; err != nil {
			return nil, err
		}
		for _, row := range waiting {
			if row.Kind == DailyReportBilling {
				delete(retryBilling, row.Start)
			} else {
				delete(retryUsage, row.Start)
			}
		}
	} else if automatic.RepairKind == "" {
		restoring, err = needsDailyReportRestoration(db, start)
		if err != nil {
			return nil, err
		}
		if restoring {
			usageOnly = false
		}
	}
	if automatic.RepairKind != "" {
		current, err := historicalImageRepairHead(db, start, automatic.RepairKind)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		if current != automatic.ExpectedGeneration {
			return nil, discardDailyReportRepair(db, start, DailyReportRebuildRevision{
				RequestedAt: automatic.RequestedAt, RepairKind: automatic.RepairKind, ExpectedGeneration: automatic.ExpectedGeneration,
			})
		}
		set = map[DailyReportScope]bool{{Start: start, Kind: automatic.RepairKind}: true}
	} else if !usageOnly {
		set[DailyReportScope{Start: start, Kind: DailyReportBilling}] = true
		if !restoring && automatic.OriginalReplayVersion > 0 && automatic.DetailProjectionVersion == CustomerBillingDetailProjectionVersion &&
			start < today-billingReportDaySeconds {
			var current int64
			if err := db.Model(&usageReportDay{}).Where("start = ? AND meter_version = ? AND incomplete = ? AND as_of >= ?",
				start, usageReportMeterVersion, false, start+billingReportDaySeconds+dailyReportCloseDelay).Count(&current).Error; err != nil {
				return nil, err
			}
			if current > 0 {
				delete(set, DailyReportScope{Start: start, Kind: DailyReportUsage})
			} else {
				if err := db.Table("billing_report_heads AS h").Joins("JOIN billing_report_generations g ON g.id = h.generation").
					Where("h.start = ? AND g.original_replay_version = ? AND g.detail_projection_version = ? AND g.incomplete = ? AND h.as_of >= ?",
						start, CustomerOriginalReplayVersion, CustomerBillingDetailProjectionVersion, false, start+billingReportDaySeconds+dailyReportCloseDelay).
					Count(&current).Error; err != nil {
					return nil, err
				}
				if current > 0 {
					delete(set, DailyReportScope{Start: start, Kind: DailyReportBilling})
				}
			}
		}
	} else {
		var stale int64
		if err := db.Table("billing_report_heads AS h").Joins("JOIN billing_report_generations g ON g.id = h.generation").
			Where("h.start = ? AND "+staleBillingReportGeneration, start, CustomerOriginalReplayVersion, CustomerBillingDetailProjectionVersion).
			Count(&stale).Error; err != nil {
			return nil, err
		}
		if stale > 0 {
			set[DailyReportScope{Start: start, Kind: DailyReportBilling}] = true
		}
	}
	scopes := make([]DailyReportScope, 0, len(set))
	checked := make(map[DailyReportScope]bool)
	restoreDays := map[int64]bool{start: restoring}
	for {
		ranges := db.Session(&gorm.Session{NewDB: true})
		visited := 0
		for scope := range set {
			if checked[scope] {
				continue
			}
			checked[scope] = true
			if err := checkDailyReportArchive(db, scope.Start); err != nil {
				return nil, err
			}
			retrying := scope.Kind == DailyReportUsage && retryUsage[scope.Start] ||
				scope.Kind == DailyReportBilling && retryBilling[scope.Start]
			if retrying && scope.Start < start && !restoring {
				issues, err := dailyReportCoverageIssues(db.Where("COALESCE(failure_reason, '') IN ?", []string{"", "coverage"}), scope.Kind, scope.Start, scope.Start+billingReportDaySeconds)
				if err != nil {
					return nil, err
				}
				if issues[scope.Start] {
					// A stronger generation is still published and marked for review.
					continue
				}
			}
			if scope.Start >= today || scope.Start == today-billingReportDaySeconds && now < today+dailyReportCloseDelay || retrying {
				return nil, ErrDailyReportDeferred
			}
			scopes = append(scopes, scope)
			visited++
			if scope.Kind == DailyReportBilling {
				ranges = ranges.Or("delivery.created_at >= ? AND delivery.created_at < ?", scope.Start, scope.Start+billingReportDaySeconds)
			} else {
				ranges = ranges.Or("task.finish_time >= ? AND task.finish_time < ?", scope.Start, scope.Start+billingReportDaySeconds)
			}
		}
		if visited == 0 {
			break
		}
		if err := usageReportBeforeBatch(ctx); err != nil {
			return nil, err
		}
		var events []struct {
			CreatedAt  int64
			FinishTime int64
		}
		// Restored deliveries can predate both check timestamps. Expand
		// only the affected day, leaving ordinary rechecks incremental.
		eventsQuery := db.Table("task_billing_deliveries AS delivery").
			Select("delivery.created_at, task.finish_time").
			Joins("JOIN tasks AS task ON task.id = delivery.task_row_id").
			Joins("LEFT JOIN billing_report_heads AS bill ON delivery.created_at >= bill.start AND delivery.created_at < bill.start + 86400").
			Joins("LEFT JOIN usage_report_days AS usage_day ON task.finish_time >= usage_day.start AND task.finish_time < usage_day.start + 86400").
			Where("delivery.after_quota < delivery.before_quota AND task.finish_time > 0").Where(ranges)
		recent := db.Session(&gorm.Session{NewDB: true}).Where("delivery.delivered_at > 0 AND delivery.suppress_log = ?", false).
			Where("bill.start IS NULL OR delivery.delivered_at >= " + reportCheckedThrough("bill") + " OR usage_day.start IS NULL OR delivery.delivered_at >= " + reportCheckedThrough("usage_day"))
		for day, restore := range restoreDays {
			if restore {
				recent = recent.Or("delivery.created_at >= ? AND delivery.created_at < ? OR task.finish_time >= ? AND task.finish_time < ?", day, day+86400, day, day+86400)
			}
		}
		err := eventsQuery.Where(recent).
			Group("delivery.created_at, task.finish_time").Find(&events).Error
		if err != nil {
			return nil, err
		}
		var related []DailyReportScope
		for _, event := range events {
			at := time.Unix(event.CreatedAt, 0).In(UsageAnalyticsZone())
			occurrence := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, at.Location()).Unix()
			at = time.Unix(event.FinishTime, 0).In(UsageAnalyticsZone())
			completion := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, at.Location()).Unix()
			// A same-day delivery racing a usage-only selection can add a
			// runnable bill. Its independent cooldown must not block usage.
			if occurrence == completion && (!usageOnly || occurrence != start || retryBilling[occurrence]) {
				continue
			}
			for _, scope := range []DailyReportScope{{Start: occurrence, Kind: DailyReportBilling}, {Start: completion, Kind: DailyReportUsage}} {
				if !set[scope] {
					set[scope] = true
					related = append(related, scope)
				}
			}
		}
		if len(related) == 0 {
			break
		}
		// A queued correction for a related day can share this publication.
		// A separately deferred projection keeps its request for a later run.
		var requests []billingReportRebuild
		days := make([]int64, 0, len(related))
		for _, scope := range related {
			days = append(days, scope.Start)
			if _, seen := restoreDays[scope.Start]; !seen && automatic.RepairKind == "" {
				needed, err := needsDailyReportRestoration(db, scope.Start)
				if err != nil {
					return nil, err
				}
				restoreDays[scope.Start] = needed
				if needed {
					restoring = true
					set[DailyReportScope{Start: scope.Start, Kind: DailyReportBilling}] = true
					set[DailyReportScope{Start: scope.Start, Kind: DailyReportUsage}] = true
				}
			}
		}
		if err := db.Where("start IN ?", days).Find(&requests).Error; err != nil {
			return nil, err
		}
		for _, request := range requests {
			if request.RequestedAt > 0 && request.RepairKind == "" && !retryBilling[request.Start] && !retryUsage[request.Start] {
				set[DailyReportScope{Start: request.Start, Kind: DailyReportBilling}] = true
				set[DailyReportScope{Start: request.Start, Kind: DailyReportUsage}] = true
			}
		}
	}
	sort.Slice(scopes, func(i, j int) bool {
		if scopes[i].Start == scopes[j].Start {
			return scopes[i].Kind < scopes[j].Kind
		}
		return scopes[i].Start < scopes[j].Start
	})
	return scopes, nil
}
