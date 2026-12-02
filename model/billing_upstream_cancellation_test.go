package model

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUpstreamCancellationUsagePublishesWithoutChangingSettlement(t *testing.T) {
	db, start, end := setupBillingReportTest(t)
	ctx := context.Background()
	const channel = 77
	baseURL := "https://billing.example"
	require.NoError(t, db.Create(&Channel{Id: channel, Name: "upstream", BaseURL: &baseURL}).Error)
	newLog := func(id string, output int, path, status string) Log {
		return Log{UserId: 7, ChannelId: channel, TokenId: 42, ModelName: "claude-test",
			CreatedAt: start + 1, Type: LogTypeConsume, IsStream: true, RequestId: id, Quota: 11, PromptTokens: 123, CompletionTokens: output,
			Other: `{"contract_applicable":false,"group_ratio":1,"model_ratio":1,"usage_semantic":"anthropic","cache_tokens":0,"cache_creation_tokens":0,"stream_status":{"end_reason":"client_gone","response_status":"` + status + `"},"admin_info":{"usage_billing_path":"` + path + `"}}`}
	}
	rows := []Log{
		newLog("interrupted", 40, "billing-usage-anthropic-estimated", ""),
		newLog("reported", 123, "billing-usage-anthropic", "completed"),
		newLog("old-missing-id", 3, "billing-usage-anthropic-estimated", ""),
	}
	require.NoError(t, db.Create(&rows).Error)
	require.NoError(t, BuildBillingReportDay(ctx, start, "billing-test", "runner", nil, nil))
	old, oldVersion, err := ResolveBillingReport(ctx, start, end, "")
	require.NoError(t, err)
	filter := UpstreamBillingDetailFilter{Start: start, End: end, ChannelIds: []int{channel}, URLKey: baseURL}
	before, err := GetUpstreamBillingDetails(old, filter, 1, 10, false)
	require.NoError(t, err)
	require.Len(t, before.Items, 3)
	var beforeCancellation []UpstreamCancellationCandidate
	require.NoError(t, ScanUpstreamCancellations(old, filter, func(row UpstreamCancellationCandidate) error {
		beforeCancellation = append(beforeCancellation, row)
		return nil
	}))
	require.Len(t, beforeCancellation, 3)
	assert.Empty(t, beforeCancellation[0].Call.ID)
	assert.Equal(t, "reported", beforeCancellation[1].Detail.Source)

	receipt := UpstreamUsageReceiptInput{
		Candidate: UpstreamCancellationCandidate{LogID: int64(rows[0].Id), ChannelID: channel, RequestID: rows[0].RequestId, CreatedAt: start + 1,
			Call: UpstreamUsageCall{ID: "call-1", Scope: strings.Repeat("a", 64)}},
		Receipt: UpstreamUsageReceipt{Usage: UpstreamUsageTokens{InputTokens: 123, OutputTokens: 740}},
	}
	require.NoError(t, db.Create(&billingReportRebuild{Start: start, RequestedAt: 1, DetailProjectionVersion: 7}).Error)
	inserted, err := SaveUpstreamUsageReceipts(ctx, []UpstreamUsageReceiptInput{receipt}, 10, "batch-one")
	require.NoError(t, err)
	assert.Equal(t, 1, inserted)
	inserted, err = SaveUpstreamUsageReceipts(ctx, []UpstreamUsageReceiptInput{receipt}, 10, "batch-two")
	require.NoError(t, err)
	assert.Zero(t, inserted)
	var queued billingReportRebuild
	require.NoError(t, db.Take(&queued).Error)
	assert.Equal(t, start, queued.Start)
	assert.Greater(t, queued.RequestedAt, int64(1))
	assert.Equal(t, 7, queued.DetailProjectionVersion)

	conflict := receipt
	conflict.Candidate.LogID = int64(rows[2].Id)
	conflict.Candidate.RequestID = rows[2].RequestId
	_, err = SaveUpstreamUsageReceipts(ctx, []UpstreamUsageReceiptInput{conflict}, 10, "batch-conflict")
	require.Error(t, err)

	pinnedBefore, err := GetUpstreamBillingDetails(old, filter, 1, 10, false)
	require.NoError(t, err)
	assert.Equal(t, before.Items, pinnedBefore.Items)
	require.NoError(t, BuildBillingReportDay(ctx, start, "billing-test", "runner", nil, nil))
	current, currentVersion, err := ResolveBillingReport(ctx, start, end, "")
	require.NoError(t, err)
	require.NotEqual(t, oldVersion.Version, currentVersion.Version)
	after, err := GetUpstreamBillingDetails(current, filter, 1, 10, false)
	require.NoError(t, err)
	byRequest := make(map[string]UpstreamBillingDetailItem)
	for _, item := range after.Items {
		byRequest[item.RequestId] = item
	}
	synced := byRequest["interrupted"]
	require.NotNil(t, synced.Cancellation)
	require.NotNil(t, synced.Cancellation.Confirmed)
	assert.EqualValues(t, 740, synced.Cancellation.Confirmed.OutputTokens)
	assert.EqualValues(t, 700, synced.Cancellation.Delta.OutputTokens)
	assert.EqualValues(t, 40, synced.OutputTokens)
	require.NotNil(t, byRequest["old-missing-id"].Cancellation)
	assert.Nil(t, byRequest["old-missing-id"].Cancellation.Confirmed)

	summary, err := GetUpstreamSummaryPage(current, start, end, start, UpstreamSummaryPageFilter{
		Level: "url_models", ChannelID: channel, ReportURL: baseURL, Page: 1, PageSize: 10,
	})
	require.NoError(t, err)
	require.Len(t, summary.ModelRows, 1)
	usage := summary.ModelRows[0].Usage
	require.NotNil(t, usage.Cancellation)
	assert.EqualValues(t, 166, usage.OutputTokens)
	assert.EqualValues(t, 3, usage.Cancellation.Requests)
	assert.EqualValues(t, 2, usage.Cancellation.Confirmed)
	assert.EqualValues(t, 863, usage.Cancellation.Final.OutputTokens)
	assert.EqualValues(t, 700, usage.Cancellation.Delta.OutputTokens)
	var original Log
	require.NoError(t, db.First(&original, rows[0].Id).Error)
	assert.Equal(t, rows[0].Other, original.Other)
	assert.Equal(t, rows[0].Quota, original.Quota)
	assert.Equal(t, rows[0].CompletionTokens, original.CompletionTokens)
}
