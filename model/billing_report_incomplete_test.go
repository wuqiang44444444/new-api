package model

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIncompleteBillingDaySeparatesEvidenceAndPublishedAmounts(t *testing.T) {
	f := setupRestoration(t)
	task := Task{TaskID: "private", UserId: 7, ChannelId: 21, PrivateData: TaskPrivateData{TokenId: 3}, Status: TaskStatusSuccess}
	require.NoError(t, f.db.Create(&task).Error)
	require.NoError(t, f.db.Model(&billingReportLine{}).Where("generation=?", f.bill.Generation).Update("request_id", fmt.Sprintf("task-billing:%d:create", task.ID)).Error)
	events := []TaskBillingDelivery{
		{TaskRowID: task.ID, Event: "create", AfterQuota: 40, CreatedAt: f.start + 10, DeliveredAt: f.start + 11},
		{TaskRowID: task.ID, Event: "adjustment", BeforeQuota: 40, AfterQuota: 20, CreatedAt: f.start + 20, DeliveredAt: f.start + 21},
		{TaskRowID: task.ID, Event: "refund", CreatedAt: f.start + 25, DeliveredAt: f.start + 26, SuppressLog: true},
		{TaskRowID: task.ID, Event: "complete", CreatedAt: f.start + 26},
		{TaskRowID: task.ID, Event: "customer_refund", CreatedAt: f.start + 86400, DeliveredAt: f.start + 86401},
	}
	require.NoError(t, f.db.Create(&events).Error)
	ctx, report, err := ResolveBillingReport(t.Context(), f.start, f.start+86399, "")
	require.NoError(t, err)
	assert.Empty(t, report.IncompleteDates)
	report.IncludeIncompleteDates()
	assert.Equal(t, []string{f.date}, report.IncompleteDates)
	result, err := GetIncompleteBillingDay(ctx, f.start, 1)
	require.NoError(t, err)
	assert.EqualValues(t, 1, result.CustomerRows)
	assert.EqualValues(t, 40, result.NetQuota)
	assert.Equal(t, 1, result.Total)
	require.Len(t, result.Items, 1)
	assert.Equal(t, unmatchedBillingDelivery{TaskRowID: task.ID, UserID: 7, Event: "adjustment", BeforeQuota: 40, AfterQuota: 20, CreatedAt: f.start + 20}, result.Items[0])
	_, err = GetIncompleteBillingDay(ctx, f.start+86400, 1)
	require.ErrorIs(t, err, ErrBillingReportChanged)
	require.NoError(t, f.db.Model(&billingReportGeneration{}).Where("id=?", f.bill.Generation).Update("incomplete", false).Error)
	_, err = GetIncompleteBillingDay(ctx, f.start, 1)
	require.ErrorIs(t, err, ErrBillingReportChanged)
}

func TestIncompleteBillingDayIncludesNewLogsDespiteRetentionAndMissingDelivery(t *testing.T) {
	f := setupRestoration(t)
	task := Task{TaskID: "early", UserId: 7, Status: TaskStatusSuccess}
	require.NoError(t, f.db.Create(&task).Error)
	require.NoError(t, f.db.Create(&TaskBillingDelivery{TaskRowID: task.ID, Event: "create", AfterQuota: 90, CreatedAt: f.start, DeliveredAt: f.start + 1}).Error)
	require.NoError(t, f.db.Create(&BillingStatementRetention{UserId: 7, PeriodStart: f.start, Status: BillingStatementRetentionPartial}).Error)
	require.NoError(t, f.db.Create(&SystemTask{Type: SystemTaskTypeLogCleanup, TaskID: "partial", Status: SystemTaskStatusFailed, Payload: fmt.Sprintf(`{"target_timestamp":%d}`, f.start+5)}).Error)
	require.NoError(t, f.db.Create(&Log{UserId: 7, TokenId: 3, ChannelId: 21, CreatedAt: f.start + 45, Type: LogTypeConsume, Quota: 60, ModelName: "test"}).Error)
	ctx, revisions, err := f.prepare(t)
	require.NoError(t, err)
	require.NoError(t, BuildUsageReportDay(ctx, f.date, "billing-test", "runner", nil))
	require.NoError(t, BuildBillingReportDay(ctx, f.start, "billing-test", "runner", nil, nil))
	require.NoError(t, PublishScheduledDailyReport(ctx, f.scopes, "billing-test", "runner", f.start, revisions))
	ctx, report, err := ResolveBillingReport(t.Context(), f.start, f.start+86399, "")
	require.NoError(t, err)
	assert.Equal(t, 1, report.IncompleteDays)
	result, err := GetIncompleteBillingDay(ctx, f.start, 1)
	require.NoError(t, err)
	assert.EqualValues(t, 2, result.CustomerRows)
	assert.EqualValues(t, 100, result.NetQuota)
	assert.Equal(t, 1, result.Total)
	list, err := GetBillingCustomerStatementList(ctx, f.start, f.start+86399, "", "", "net_quota", "desc", 1, 20)
	require.NoError(t, err)
	assert.EqualValues(t, 100, list.Summary.Usage.NetQuota)
	var usage usageReportDay
	require.NoError(t, f.db.First(&usage).Error)
	assert.True(t, usage.Incomplete)
	assert.EqualValues(t, 2, usage.SourceRows)
}

func TestIncompleteBillingDayRejectsConflictingDelivery(t *testing.T) {
	for _, tc := range []struct {
		name   string
		quotas []int
	}{
		{"wrong amount", []int{60}},
		{"duplicate", []int{90, 90}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setupRestoration(t)
			task := Task{TaskID: "early", UserId: 7, Status: TaskStatusSuccess}
			require.NoError(t, f.db.Create(&task).Error)
			require.NoError(t, f.db.Create(&TaskBillingDelivery{TaskRowID: task.ID, Event: "create", AfterQuota: 90, CreatedAt: f.start, DeliveredAt: f.start + 1}).Error)
			for _, q := range tc.quotas {
				require.NoError(t, f.db.Create(&Log{UserId: 7, CreatedAt: f.start, Type: LogTypeConsume, Quota: q, RequestId: fmt.Sprintf("task-billing:%d:create", task.ID), ModelName: "test"}).Error)
			}
			_, _, err := f.prepare(t)
			require.ErrorIs(t, err, errDailyReportCoverageDecreased)
			ctx, _, err := ResolveBillingReport(t.Context(), f.start, f.start+86399, f.bill.Generation)
			require.NoError(t, err)
			result, err := GetIncompleteBillingDay(ctx, f.start, 1)
			require.NoError(t, err)
			assert.EqualValues(t, 40, result.NetQuota)
			assert.Equal(t, 1, result.Total)
		})
	}
}

func TestIncompleteBillingDayPagesByDeliveryAndProtectsSummaryOnly(t *testing.T) {
	f := setupRestoration(t)
	const firstTask int64 = 9007199254740993
	deliveries := make([]TaskBillingDelivery, 51)
	for i := range deliveries {
		deliveries[i] = TaskBillingDelivery{TaskRowID: firstTask + int64(i), Event: "create", AfterQuota: 15, CreatedAt: f.start + 10, DeliveredAt: f.start + 11}
	}
	require.NoError(t, f.db.Create(&deliveries).Error)
	ctx, _, err := ResolveBillingReport(t.Context(), f.start, f.start+86399, f.bill.Generation)
	require.NoError(t, err)
	first, err := GetIncompleteBillingDay(ctx, f.start, 1)
	require.NoError(t, err)
	require.Len(t, first.Items, 50)
	assert.Equal(t, 51, first.Total)
	assert.Equal(t, firstTask, first.Items[0].TaskRowID)
	second, err := GetIncompleteBillingDay(ctx, f.start, 2)
	require.NoError(t, err)
	require.Len(t, second.Items, 1)
	assert.Equal(t, firstTask+50, second.Items[0].TaskRowID)
	assert.Zero(t, second.Items[0].UserID)
	assert.Equal(t, first.NetQuota, second.NetQuota)

	require.NoError(t, f.db.Where("generation=?", f.bill.Generation).Delete(&billingReportLine{}).Error)
	require.NoError(t, f.db.Model(&billingReportGeneration{}).Where("id=?", f.bill.Generation).Update("historical_source", dailyReportSourceSummary).Error)
	ctx, _, err = ResolveBillingReport(t.Context(), f.start, f.start+86399, f.bill.Generation)
	require.NoError(t, err)
	summary, err := GetIncompleteBillingDay(ctx, f.start, 1)
	require.NoError(t, err)
	assert.True(t, summary.SummaryOnly)
	assert.Empty(t, summary.Items)
}
