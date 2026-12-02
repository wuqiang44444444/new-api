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

func TestImageFullRefundDailyReportsUpgradeAutomatically(t *testing.T) {
	t.Run("cross-day delivery survives log cleanup", func(t *testing.T) {
		testImageFullRefundReportUpgrade(t, false)
	})
	t.Run("reconstruction would lose prior paid usage", func(t *testing.T) {
		testImageFullRefundReportUpgrade(t, true)
	})
}

func testImageFullRefundReportUpgrade(t *testing.T, losePaidTask bool) {
	t.Helper()
	db := setupVersionServiceTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.TaskBillingDelivery{}, &model.SystemTask{}, &model.SystemTaskLock{}, &model.Token{}))
	prepareDailyReportExportTest(t)
	ctx := t.Context()
	now := time.Now().In(model.UsageAnalyticsZone())
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	billingDay := today.AddDate(0, 0, -120)
	usageDay := billingDay.AddDate(0, 0, -1)
	yesterday := today.AddDate(0, 0, -1)
	start, end := billingDay.Unix(), billingDay.AddDate(0, 0, 1).Unix()-1
	require.NoError(t, db.Create(&model.User{Id: 7, Username: "fixture", Quota: 100000}).Error)
	task, delivery := imageStatementRefundFixture(t, model.BillingReconciliationModePerImage, start+1)
	task.SubmitTime, task.FinishTime = start-2, start-1
	require.NoError(t, db.Create(task).Error)
	delivery.TaskRowID = task.ID
	log, err := BuildTaskBillingDeliveryLog(task, delivery)
	require.NoError(t, err)
	log.CreatedAt = delivery.CreatedAt
	log.RequestId = fmt.Sprintf("task-billing:%d:complete", task.ID)
	var metadata map[string]any
	require.NoError(t, common.UnmarshalJsonStr(log.Other, &metadata))
	admin, ok := metadata["admin_info"].(map[string]any)
	require.True(t, ok)
	delete(admin, model.StatementOriginalQuotaLogKey)
	delete(admin, model.StatementImageRefundModeLogKey)
	delete(admin, model.StatementImagePrechargeLogKey)
	raw, err := common.Marshal(metadata)
	require.NoError(t, err)
	log.Other = string(raw)
	require.NoError(t, db.Create(log).Error)
	require.NoError(t, db.Create(&model.Log{
		UserId: 7, TokenId: 7, ChannelId: 42, ModelName: "paid", Type: model.LogTypeConsume,
		CreatedAt: start + 20, RequestId: "ordinary-paid", Quota: 80,
		Other: `{"group_ratio":0.8,"contract_applicable":false,"model_ratio":1,"admin_info":{"statement_original_quota":100}}`,
	}).Error)
	var paidTask *model.Task
	if losePaidTask {
		paidTask = newWorkerImageTask(7, 50)
		paidTask.Status, paidTask.BillingState = model.TaskStatusSuccess, model.TaskBillingStateSettled
		paidTask.SubmitTime, paidTask.FinishTime = start-2, start-1
		paidTask.PrivateData.TokenId = paidTask.AppID
		paidTask.Properties.OriginModelName = "paid-task"
		require.NoError(t, db.Create(paidTask).Error)
		require.NoError(t, db.Create(&model.Log{
			UserId: paidTask.UserId, TokenId: paidTask.AppID, ChannelId: paidTask.ChannelId,
			ModelName: "paid-task", Type: model.LogTypeConsume, CreatedAt: start + 2, Quota: 50, Group: paidTask.Group,
			RequestId: fmt.Sprintf("task-billing:%d:complete", paidTask.ID),
			Other:     fmt.Sprintf(`{"task_id":%q,"billing_unit":"token"}`, paidTask.TaskID),
		}).Error)
	}

	const taskID, runner = "export-fixture", "runner"
	worker := &model.SystemTask{TaskID: taskID}
	require.NoError(t, model.BuildBillingReportDay(ctx, yesterday.Unix(), taskID, runner, nil, nil))
	require.NoError(t, model.BuildUsageReportDay(ctx, yesterday.Format(time.DateOnly), taskID, runner, nil))
	require.NoError(t, model.BuildBillingReportDay(ctx, start, taskID, runner, nil, nil))
	require.NoError(t, model.BuildUsageReportDay(ctx, usageDay.Format(time.DateOnly), taskID, runner, nil))
	pinned, oldBill, err := model.ResolveBillingReport(ctx, start, end, "")
	require.NoError(t, err)
	filters := model.CustomerExportFilters{StartTimestamp: start, EndTimestamp: end + 1}
	rows, _, err := model.ReadBillingReportCustomerExportBatch(pinned, 7, filters, 0, 100)
	require.NoError(t, err)
	if losePaidTask {
		require.Len(t, rows, 3)
	} else {
		require.Len(t, rows, 2)
	}
	require.Empty(t, rows[0].RecordedOriginal)
	period, err := model.ResolveUsageAnalyticsPeriod("day", usageDay.Format(time.DateOnly), now.Unix())
	require.NoError(t, err)
	oldUsage, err := model.FreezeUsageReportReferences(ctx, period, nil)
	require.NoError(t, err)
	require.Len(t, oldUsage, 1)

	// Start from old published projections and an exhausted version-12 cursor.
	require.NoError(t, db.Table("billing_report_generations").Where("id = ?", oldBill.Version).Update("original_replay_version", 12).Error)
	require.NoError(t, db.Table("usage_report_days").Where("start = ?", usageDay.Unix()).Update("meter_version", 10).Error)
	require.NoError(t, db.Table("usage_report_day_rows").Where("generation = ? AND user_id = -1", oldUsage[0].Generation).
		Update("payload", fmt.Sprintf(`{"Start":%d,"Generation":%q,"MeterVersion":10}`, usageDay.Unix(), oldUsage[0].Generation)).Error)
	require.NoError(t, db.Table("billing_report_source_cursors").Create(map[string]any{
		"id": 2, "original_replay_version": 12, "replay_before": 0,
	}).Error)
	require.NoError(t, db.Create(&delivery).Error)
	if paidTask != nil {
		require.NoError(t, db.Delete(paidTask).Error)
	}
	require.NoError(t, db.Create(&model.SystemTask{
		TaskID: "prior-log-cleanup", Type: model.SystemTaskTypeLogCleanup, Status: model.SystemTaskStatusSucceeded,
		Payload: fmt.Sprintf(`{"target_timestamp":%d}`, start),
	}).Error)
	_, pendingBill, err := model.ResolveBillingReport(ctx, start, end, "")
	require.NoError(t, err)
	assert.Equal(t, []string{billingDay.Format(time.DateOnly)}, pendingBill.RebuildingDays)
	_, _, err = model.ResolveBillingReport(ctx, start, end, oldBill.Version)
	require.Error(t, err)
	_, pendingUsage, err := model.GetPublishedUsageCustomer(ctx, period, 7, "")
	require.NoError(t, err)
	assert.Equal(t, []string{usageDay.Format(time.DateOnly)}, pendingUsage.RebuildingDays)
	_, err = model.FreezeUsageReportReferences(ctx, period, oldUsage)
	require.Error(t, err)

	require.NoError(t, runDailyReport(ctx, worker, runner, context.Context.Err))
	usage, publishedUsage, err := model.GetPublishedUsageCustomerByBillingMode(ctx, period, 7, task.Properties.OriginModelName)
	require.NoError(t, err)
	assert.Empty(t, publishedUsage.RebuildingDays)
	require.Len(t, publishedUsage.References, 1)
	assert.NotEqual(t, oldUsage[0].Generation, publishedUsage.References[0].Generation)
	if losePaidTask {
		paid, retained, err := model.GetPublishedUsageCustomerByBillingMode(ctx, period, 7, "paid-task")
		require.NoError(t, err)
		assert.Equal(t, []string{period.Date}, retained.IncompleteDays)
		assert.EqualValues(t, 1, paid.Total.TotalCalls)
		assert.EqualValues(t, 50, paid.Total.NetQuota)
		return
	}
	require.Len(t, usage.Keys, 1)
	require.Len(t, usage.Keys[0].Models, 1)
	imageUsage := usage.Keys[0].Models[0]
	assert.Equal(t, model.BillingReconciliationModePerImage, imageUsage.BillingMode)
	assert.True(t, imageUsage.Total.ImageCountKnown)
	assert.Zero(t, imageUsage.Total.ImageCount)
	_, pendingBill, err = model.ResolveBillingReport(ctx, start, end, "")
	require.NoError(t, err)
	require.Equal(t, []string{billingDay.Format(time.DateOnly)}, pendingBill.RebuildingDays)

	// A new worker can publish the pending billing replay using the durable queue.
	const resumedRunner = "resumed-runner"
	require.NoError(t, db.Model(&model.SystemTaskLock{}).Where("type = ?", model.UsageReportTaskType).
		Updates(map[string]any{"locked_by": resumedRunner, "locked_until": time.Now().Add(time.Minute).Unix()}).Error)
	require.NoError(t, runDailyReport(ctx, &model.SystemTask{TaskID: taskID}, resumedRunner, context.Context.Err))
	pinned, publishedBill, err := model.ResolveBillingReport(ctx, start, end, "")
	require.NoError(t, err)
	require.Equal(t, 1, publishedBill.PublishedDays)
	assert.NotEqual(t, oldBill.Version, publishedBill.Version)
	rows, _, err = model.ReadBillingReportCustomerExportBatch(pinned, 7, filters, 0, 100)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.True(t, rows[0].ImageTaskFullyRefunded)
	assert.Equal(t, "0", rows[0].RecordedOriginal)
	assert.Equal(t, common.GetPointer(int64(0)), rows[0].BillableImageCount)
	assert.Equal(t, "100", rows[1].RecordedOriginal)
	statement, err := model.GetBillingCustomerStatement(pinned, 7, start, end, "api_key", 0, "", "")
	require.NoError(t, err)
	assert.EqualValues(t, 80, statement.Summary.NetQuota)
	var unchanged model.Log
	require.NoError(t, db.First(&unchanged, log.Id).Error)
	assert.Equal(t, log.Other, unchanged.Other)
	assert.Zero(t, unchanged.Quota)
	var wallet model.User
	require.NoError(t, db.First(&wallet, task.UserId).Error)
	assert.Equal(t, 100000, wallet.Quota)
}
