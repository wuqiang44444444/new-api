package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScheduledRecheckSurvivesRestart(t *testing.T) {
	db := setupVersionServiceTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.TaskBillingDelivery{}, &model.SystemTask{}, &model.SystemTaskLock{}, &model.ArkPrefixCache{}, &model.ArkPrefixCacheHour{}))
	prepareDailyReportExportTest(t)
	now := time.Now().In(model.UsageAnalyticsZone())
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	day := today.AddDate(0, 0, -2)
	start := day.Unix()
	ctx := t.Context()
	require.NoError(t, db.Create(&model.User{Id: 7, Username: "recheck"}).Error)
	require.NoError(t, db.Create(&model.Log{UserId: 7, TokenId: 3, ModelName: "test", Type: model.LogTypeConsume, Quota: 100, CreatedAt: start + 12}).Error)
	require.NoError(t, model.BuildUsageReportDay(ctx, day.Format(time.DateOnly), "export-fixture", "runner", nil))
	require.NoError(t, model.BuildBillingReportDay(ctx, start, "export-fixture", "runner", nil, func(l *model.Log, r *model.CustomerExportRow) {
		attachCustomerExportBillingExplanation(l, r, common.QuotaPerUnit)
	}))
	var generation string
	require.NoError(t, db.Table("billing_report_heads").Select("generation").Scan(&generation).Error)
	var meter int
	require.NoError(t, db.Table("usage_report_days").Select("meter_version").Scan(&meter).Error)
	for _, table := range []string{"usage_report_days", "billing_report_heads"} {
		require.NoError(t, db.Table(table).Where("start=?", start).Update("as_of", start+86400+10800).Error)
		// Populate the rest of the discovery window so an earlier gap cannot mask T+2.
		for i := 1; i <= 90; i++ {
			if i == 2 {
				continue
			}
			row := map[string]any{"start": today.AddDate(0, 0, -i).Unix(), "generation": common.GetUUID(), "as_of": today.Add(6 * time.Hour).Unix()}
			if table == "usage_report_days" {
				row["meter_version"] = meter
			}
			require.NoError(t, db.Table(table).Create(row).Error)
		}
	}
	clock := today.Add(6 * time.Hour)
	selected, _, due, _, err := model.NextDailyReportDay(ctx, today.Unix(), clock.Unix())
	require.NoError(t, err)
	require.True(t, due)
	require.Equal(t, start, selected)
	require.NoError(t, runDailyReportAt(model.WithLowPriorityDailyReport(ctx), &model.SystemTask{TaskID: "export-fixture"}, "runner", context.Context.Err, clock))
	_, _, due, _, err = model.NextDailyReportDay(context.Background(), today.Unix(), clock.Unix()+1)
	require.NoError(t, err)
	assert.False(t, due)
	var current string
	require.NoError(t, db.Table("billing_report_heads").Select("generation").Where("start=?", start).Scan(&current).Error)
	assert.Equal(t, generation, current)
	for _, table := range []string{"billing_report_generations", "billing_report_lines"} {
		var count int64
		require.NoError(t, db.Table(table).Count(&count).Error)
		assert.EqualValues(t, 1, count)
	}
}

func TestScheduledRestorationKeepsOldReferencesAfterRetry(t *testing.T) {
	db := setupVersionServiceTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.TaskBillingDelivery{}, &model.SystemTask{}, &model.SystemTaskLock{}, &model.ArkPrefixCache{}, &model.ArkPrefixCacheHour{}, &model.BillingStatementRetention{}))
	prepareDailyReportExportTest(t)
	ctx := model.WithLowPriorityDailyReport(t.Context())
	now := time.Now().In(model.UsageAnalyticsZone())
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	day := today.AddDate(0, 0, -121)
	start, date := day.Unix(), day.Format(time.DateOnly)
	task := &model.SystemTask{TaskID: "export-fixture"}
	require.NoError(t, db.Create(&model.User{Id: 7, Username: "restoration"}).Error)
	marker := model.BillingStatementRetention{UserId: 7, PeriodStart: time.Date(day.Year(), day.Month(), 1, 0, 0, 0, 0, day.Location()).Unix(), Status: model.BillingStatementRetentionPartial}
	require.NoError(t, db.Create(&marker).Error)
	require.NoError(t, db.Create(&model.Log{UserId: 7, TokenId: 3, ModelName: "test", Type: model.LogTypeConsume, Quota: 100, CreatedAt: start + 12}).Error)
	require.NoError(t, model.BuildUsageReportDay(ctx, date, task.TaskID, "runner", nil))
	require.NoError(t, model.BuildBillingReportDay(ctx, start, task.TaskID, "runner", nil, explainDailyReport))
	period, err := model.ResolveUsageAnalyticsPeriod("day", date, now.Unix())
	require.NoError(t, err)
	frozen, err := model.FreezeUsageReportExport(ctx, period, nil)
	require.NoError(t, err)
	require.Equal(t, []string{date}, frozen.IncompleteDays)
	_, old, err := model.ResolveBillingReport(ctx, start, start+86399, "")
	require.NoError(t, err)
	require.Equal(t, 1, old.IncompleteDays)
	require.NoError(t, model.DeferDailyReportDate(ctx, start, model.DailyReportUsage, model.ErrDailyReportDeferred))
	require.NoError(t, db.Table("daily_report_retries").Where("start=?", start).Update("retry_at", today.Unix()-1).Error)
	require.NoError(t, db.Where("period_start=?", marker.PeriodStart).Delete(&marker).Error)
	require.NoError(t, runDailyReportAt(ctx, task, "runner", context.Context.Err, today.Add(time.Hour)))
	_, current, err := model.ResolveBillingReport(ctx, start, start+86399, old.Version)
	require.NoError(t, err)
	assert.Zero(t, current.IncompleteDays)
	refreshed, err := model.FreezeUsageReportExport(ctx, period, frozen.References)
	require.NoError(t, err)
	assert.Empty(t, refreshed.IncompleteDays)
	assert.Equal(t, frozen.References, refreshed.References)
	assert.Equal(t, frozen.AsOf, refreshed.AsOf)
	assert.Equal(t, []string{date}, frozen.IncompleteDays)
	var n int64
	require.NoError(t, db.Table("daily_report_retries").Where("start=?", start).Count(&n).Error)
	assert.Zero(t, n)
}

func TestScheduledRestorationYieldsToManualDay(t *testing.T) {
	db := setupVersionServiceTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.TaskBillingDelivery{}, &model.SystemTask{}, &model.SystemTaskLock{}, &model.ArkPrefixCache{}, &model.ArkPrefixCacheHour{}, &model.BillingStatementRetention{}))
	prepareDailyReportExportTest(t)
	ctx := model.WithLowPriorityDailyReport(t.Context())
	now := time.Now().In(model.UsageAnalyticsZone())
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	b := today.AddDate(0, 0, -122)
	a := b.AddDate(0, 0, 1)
	job := &model.SystemTask{TaskID: "export-fixture"}
	require.NoError(t, db.Create(&model.User{Id: 7, Username: "restore"}).Error)
	for _, d := range []time.Time{a, b} {
		require.NoError(t, db.Create(&model.Log{UserId: 7, TokenId: 3, ModelName: "test", Type: model.LogTypeConsume, Quota: 100, CreatedAt: d.Unix() + 12}).Error)
		require.NoError(t, model.BuildUsageReportDay(ctx, d.Format(time.DateOnly), job.TaskID, "runner", nil))
		require.NoError(t, model.BuildBillingReportDay(ctx, d.Unix(), job.TaskID, "runner", nil, explainDailyReport))
	}
	require.NoError(t, db.Table("billing_report_generations").Where("start=?", a.Unix()).Update("incomplete", true).Error)
	task := model.Task{TaskID: "manual-linked", UserId: 7, FinishTime: b.Unix() + 10, Platform: "video", Status: model.TaskStatusSuccess}
	require.NoError(t, db.Create(&task).Error)
	require.NoError(t, db.Create(&model.TaskBillingDelivery{TaskRowID: task.ID, Event: "customer_refund", BeforeQuota: 100, AfterQuota: 70, CreatedAt: a.Unix() + 20, DeliveredAt: a.Unix() + 21}).Error)
	require.NoError(t, db.Table("billing_report_rebuilds").Create(map[string]any{"start": a.Unix(), "source_check": true, "requested_at": 10}).Error)
	require.NoError(t, model.RequestBillingReportRebuild(ctx, b.Format(time.DateOnly)))
	clock := today.Add(time.Hour)
	if now.Before(clock) {
		clock = now
	}
	require.NoError(t, runDailyReportAt(ctx, job, "runner", context.Context.Err, clock))
	day, _, due, _, err := model.NextDailyReportDay(ctx, today.Unix(), clock.Unix())
	require.NoError(t, err)
	require.True(t, due)
	require.Equal(t, b.Unix(), day)
	// A new delivery makes the manual day discover the waiting day in reverse.
	require.NoError(t, db.Model(&model.TaskBillingDelivery{}).Where("task_row_id=?", task.ID).Update("delivered_at", now.Unix()+1).Error)
	require.NoError(t, db.Create(&model.Log{UserId: 7, Type: model.LogTypeRefund, CreatedAt: a.Unix() + 20, Quota: 30, ModelName: "test", RequestId: fmt.Sprintf("task-billing:%d:customer_refund", task.ID)}).Error)
	scopes, err := model.DailyReportScopes(ctx, b.Unix(), today.Unix(), clock.Unix(), false)
	require.NoError(t, err)
	require.Contains(t, scopes, model.DailyReportScope{Start: a.Unix(), Kind: model.DailyReportBilling})
	require.NoError(t, runDailyReportAt(ctx, job, "runner", context.Context.Err, clock))
	var pending int64
	require.NoError(t, db.Table("billing_report_rebuilds").Where("start=?", b.Unix()).Count(&pending).Error)
	assert.Zero(t, pending)
}
