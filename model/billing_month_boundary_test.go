package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Reuse exactly the same events for the inclusive legacy API, daily projection,
// customer drill-down and half-open export. No live token record is required.
func TestSettlementMonthBoundary(t *testing.T) {
	db, midnight, _ := setupBillingReportTest(t)
	storage, err := common.Marshal(map[string]any{
		"billing_event": "cache_storage", "storage_unit": "token_hour",
		"hour_start": midnight, "hour_end": midnight + 3600, "storage_tokens": 100,
	})
	require.NoError(t, err)
	ctx := t.Context()
	require.NoError(t, db.Create(&Channel{Id: 21, Name: "fixture"}).Error)
	events := []Log{
		{UserId: 7, TokenId: 11, TokenName: "shared", RequestId: "charge", CreatedAt: midnight - 1, Type: LogTypeConsume, Quota: 100, Other: `{"is_task":true,"task_id":"video","task_billing_event":"create"}`},
		{UserId: 7, TokenId: 11, TokenName: "shared", RequestId: "zero", CreatedAt: midnight - 1, Type: LogTypeConsume, CompletionTokens: 9, Other: `{"task_id":"video","task_billing_event":"adjustment"}`},
		{UserId: 8, TokenId: 12, TokenName: "shared", RequestId: "other-customer", CreatedAt: midnight - 1, Type: LogTypeConsume, Quota: 400},
		{UserId: 7, TokenId: 11, TokenName: "shared", RequestId: "refund", CreatedAt: midnight, Type: LogTypeRefund, Quota: 100, Other: `{"task_id":"video","task_billing_event":"customer_refund"}`},
		{UserId: 7, TokenId: 11, TokenName: "shared", RequestId: "ark-storage:31", CreatedAt: midnight, Type: LogTypeConsume, Quota: 5, Other: string(storage)},
		{UserId: 7, TokenName: "模型测试", Content: "模型测试", RequestId: "probe", CreatedAt: midnight, Type: LogTypeConsume, Quota: 999},
	}
	for i := range events {
		events[i].ModelName = "fixture"
		events[i].ChannelId = 21
	}
	require.NoError(t, db.Create(&events).Error)
	for _, day := range []struct {
		start                           int64
		requests, gross, refund, output int64
		ids                             []string
	}{
		{midnight - billingReportDaySeconds, 1, 100, 0, 9, []string{"charge", "zero"}},
		{midnight, 0, 5, 100, 0, []string{"refund", "ark-storage:31"}},
	} {
		end := day.start + billingReportDaySeconds
		_, legacy, err := GetUserBillingStatement(7, day.start, end-1, 0, "")
		require.NoError(t, err)
		assert.Equal(t, day.requests, legacy.Requests)
		assert.Equal(t, day.gross, legacy.GrossQuota)
		assert.Equal(t, day.refund, legacy.RefundQuota)
		assert.Equal(t, day.output, legacy.CompletionTokens)
		_, breakdown, err := GetUserBillingStatementBreakdown(7, day.start, end-1, 0, "")
		require.NoError(t, err)
		assert.Equal(t, day.requests, breakdown.Requests)
		assert.Equal(t, day.gross, breakdown.GrossQuota)
		require.NoError(t, BuildBillingReportDay(ctx, day.start, "billing-test", "runner", nil, nil))
		pinned, report, err := ResolveBillingReport(ctx, day.start, end-1, "")
		require.NoError(t, err)
		require.Equal(t, 1, report.PublishedDays)
		statement, err := GetBillingCustomerStatement(pinned, 7, day.start, end-1, "api_key", 0, "", "")
		require.NoError(t, err)
		assert.Equal(t, legacy.Requests, statement.Summary.Requests)
		assert.Equal(t, legacy.GrossQuota, statement.Summary.GrossQuota)
		assert.Equal(t, legacy.RefundQuota, statement.Summary.RefundQuota)
		assert.Equal(t, day.gross-day.refund, statement.Summary.NetQuota)
		detail, err := GetBillingStatementLogs(pinned, BillingStatementLogFilter{UserId: 7, Start: day.start, End: end - 1}, 1, 10, common.RoleCommonUser)
		require.NoError(t, err)
		assert.Equal(t, day.gross-day.refund, detail.Quota)
		assert.Len(t, detail.Items, len(day.ids))
		var ids []string
		var cursor int64
		for range len(day.ids) + 1 {
			rows, next, err := ReadBillingReportCustomerExportBatch(pinned, 7, CustomerExportFilters{StartTimestamp: day.start, EndTimestamp: end}, cursor, 1)
			require.NoError(t, err)
			if len(rows) == 0 {
				break
			}
			require.Len(t, rows, 1)
			require.Greater(t, next, cursor)
			cursor = next
			assert.Equal(t, 11, rows[0].TokenId)
			ids = append(ids, rows[0].RequestId)
		}
		assert.Equal(t, day.ids, ids)
	}
}
