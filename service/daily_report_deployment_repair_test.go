package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDailyReportDeploymentRepairsMonthlyCoverageWithoutManualQueue(t *testing.T) {
	db := setupVersionServiceTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.TaskBillingDelivery{}, &model.SystemTask{}, &model.SystemTaskLock{}))
	prepareDailyReportExportTest(t)
	require.NoError(t, model.InitBillingStatementSourceTracking())
	ctx := model.WithLowPriorityDailyReport(t.Context())
	now := time.Now().In(model.UsageAnalyticsZone())
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	yesterday := today.AddDate(0, 0, -1)
	day := today.AddDate(0, -1, -3)
	month := time.Date(day.Year(), day.Month(), 1, 0, 0, 0, 0, day.Location())
	start, date := day.Unix(), day.Format(time.DateOnly)
	const taskID, runner, userID = "export-fixture", "runner", 7
	require.NoError(t, db.Create(&model.User{Id: userID, Username: "deployment-customer"}).Error)
	log := model.Log{UserId: userID, Type: model.LogTypeConsume, CreatedAt: start + 1, ModelName: "text",
		RequestId: "deployment-charge", Quota: 100, PromptTokens: 15, CompletionTokens: 7}
	require.NoError(t, db.Create(&log).Error)

	build := func(ctx context.Context, day time.Time) {
		t.Helper()
		require.NoError(t, model.BuildBillingReportDay(ctx, day.Unix(), taskID, runner, nil, nil))
		require.NoError(t, model.BuildUsageReportDay(ctx, day.Format(time.DateOnly), taskID, runner, nil))
	}
	build(ctx, day)
	build(ctx, yesterday)
	var beforeBilling, beforeUsage string
	require.NoError(t, db.Table("billing_report_heads").Select("generation").Where("start = ?", start).Scan(&beforeBilling).Error)
	require.NoError(t, db.Table("usage_report_days").Select("generation").Where("start = ?", start).Scan(&beforeUsage).Error)
	require.NoError(t, db.Table("billing_report_generations").Where("id = ?", beforeBilling).
		Updates(map[string]any{"original_replay_version": 12, "detail_projection_version": 0}).Error)
	require.NoError(t, db.Table("usage_report_days").Where("start = ?", start).Update("meter_version", 10).Error)

	marker := model.BillingStatementRetention{UserId: userID, PeriodStart: month.Unix(), Status: model.BillingStatementRetentionPartial,
		Detail: "source revision unavailable; verification required", UpdatedAt: now.Unix()}
	require.NoError(t, db.Create(&marker).Error)
	build(model.StageDailyReport(ctx), day)
	// Simulate the pre-deploy schema and an existing unexpired retry.
	require.NoError(t, db.Exec("ALTER TABLE daily_report_retries DROP COLUMN repair_requested_at").Error)
	require.NoError(t, db.Table("daily_report_retries").Create(map[string]any{
		"start": start, "kind": model.DailyReportBilling, "coverage_issue": true, "candidate_rows": 1,
		"release_version": model.CustomerOriginalReplayVersion<<8 | model.CustomerBillingDetailProjectionVersion,
		"retry_at":        now.Add(20 * time.Hour).Unix(), "failure_reason": "coverage",
	}).Error)
	var queued int64
	require.NoError(t, db.Table("billing_report_rebuilds").Count(&queued).Error)
	require.Zero(t, queued)
	require.NoError(t, model.MigrateDailyReports(db))

	again, passErr := runScheduledDailyReportPass(ctx, &model.SystemTask{TaskID: taskID}, runner, context.Context.Err)
	require.NoError(t, passErr)
	require.False(t, again)
	var afterBilling, afterUsage string
	require.NoError(t, db.Table("billing_report_heads").Select("generation").Where("start = ?", start).Scan(&afterBilling).Error)
	require.NoError(t, db.Table("usage_report_days").Select("generation").Where("start = ?", start).Scan(&afterUsage).Error)
	assert.NotEqual(t, beforeBilling, afterBilling)
	assert.NotEqual(t, beforeUsage, afterUsage)
	_, billingReport, err := model.ResolveBillingReport(ctx, start, start+86399, "")
	require.NoError(t, err)
	assert.Equal(t, 1, billingReport.IncompleteDays)
	period, err := model.ResolveUsageAnalyticsPeriod("day", date, now.Unix())
	require.NoError(t, err)
	report, usageReport, err := model.GetPublishedUsageCustomer(ctx, period, userID, "")
	require.NoError(t, err)
	assert.Equal(t, []string{date}, usageReport.IncompleteDays)
	assert.EqualValues(t, log.Quota, report.Total.NetQuota)
	require.NoError(t, db.Table("daily_report_retries").Where("start = ?", start).Count(&queued).Error)
	assert.Zero(t, queued)
	assert.ErrorIs(t, model.VerifyBillingStatementRetention(ctx, userID, month.Unix()), model.ErrBillingStatementSourceIncomplete)
}
