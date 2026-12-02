package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHistoricalStatementPreservesAllChargesAndUsesSurvivingInputEvidence(t *testing.T) {
	db, start, end := setupBillingReportTest(t)
	const other = `{"request_path":"/v1/images/edits","usage_semantic":"openai","billing_unit":"token",
		"cache_tokens":0,"cache_write_tokens_reported":true,"cache_write_tokens":0,"image":true,"image_output":70,
		"admin_info":{"usage_billing_path":"upstream"},
		"billing_tokens":{"ai":0,"ao":0,"c":40,"cc":0,"cc1h":0,"cr":0,"img":70,"img_cr":0,"img_o":50,"len":100,"p":30}}`
	logs := []Log{
		{UserId: 7, TokenId: 3, ChannelId: 4, Type: LogTypeConsume, RequestId: "deleted",
			CreatedAt: start + 1, ModelName: "image", Quota: 100, PromptTokens: 100, CompletionTokens: 90, Other: other},
		{UserId: 7, TokenId: 3, ChannelId: 4, Type: LogTypeConsume, RequestId: "retained",
			CreatedAt: start + 2, ModelName: "image", Quota: 100, PromptTokens: 100, CompletionTokens: 90, Other: other},
		{UserId: 7, TokenId: 3, ChannelId: 4, Type: LogTypeConsume, RequestId: "price-only",
			CreatedAt: start + 3, ModelName: "image", Quota: 100, PromptTokens: 100, CompletionTokens: 90, Other: other},
	}
	require.NoError(t, db.Create(&logs).Error)
	require.NoError(t, BuildBillingReportDay(t.Context(), start, "billing-test", "runner", nil, func(_ *Log, row *CustomerExportRow) {
		row.PricingRule, row.PriceConversionBasis, row.ExplanationStatus = "expression", "recorded_usd_price", "available"
		row.BillingLineItems = `[{"label":"Text Input","unit":"token","quantity":30},{"label":"Image In","unit":"token","quantity":70},{"label":"Image Cache","unit":"token","quantity":0}]`
		if row.RequestId != "price-only" {
			row.CustomerInputTokenBreakdown = &CustomerInputTokenBreakdown{InputImageTokens: common.GetPointer(int64(70))}
		}
	}))
	_, old, err := ResolveBillingReport(t.Context(), start, end, "")
	require.NoError(t, err)
	require.NoError(t, db.Model(&billingReportGeneration{}).Where("id = ?", old.Version).Update("detail_projection_version", 0).Error)
	require.NoError(t, db.Delete(&[]Log{logs[0], logs[2]}).Error)
	built, err := MigrateHistoricalDailyReport(t.Context(), DailyReportScope{Start: start, Kind: DailyReportBilling}, "billing-test", "runner")
	require.NoError(t, err)
	require.True(t, built)
	ctx, manifest, err := ResolveBillingReport(t.Context(), start, end, "")
	require.NoError(t, err)
	require.Equal(t, 1, manifest.PublishedDays)
	require.Equal(t, 1, manifest.IncompleteDays)
	rows, _, err := ReadBillingReportCustomerExportBatch(ctx, 7, CustomerExportFilters{StartTimestamp: start, EndTimestamp: end + 1}, 0, 10)
	require.NoError(t, err)
	require.Len(t, rows, 3)
	for _, row := range rows {
		assert.EqualValues(t, 100, row.Quota)
		assert.EqualValues(t, 90, row.OutputTokens)
		want := CustomerInputTokenBreakdown{InputImageTokens: common.GetPointer(int64(70))}
		switch row.RequestId {
		case "retained":
			want.InputTextTokens = common.GetPointer(int64(30))
		case "price-only":
			want.InputImageTokens = nil
		}
		assert.Equal(t, want, row.StatementInputTokenBreakdown(), row.RequestId)
	}
	pinned, _, err := ResolveBillingReport(t.Context(), start, end, old.Version)
	require.NoError(t, err)
	rows, _, err = ReadBillingReportCustomerExportBatch(pinned, 7, CustomerExportFilters{StartTimestamp: start, EndTimestamp: end + 1}, 0, 10)
	require.NoError(t, err)
	require.Len(t, rows, 3)
	for _, row := range rows {
		assert.Nil(t, row.StatementInputTokenBreakdown().InputTextTokens)
		assert.Equal(t, common.GetPointer(int64(70)), row.StatementInputTokenBreakdown().InputImageTokens)
	}
}

func TestHistoricalStatementInputConflictDefersDateAndLetsNextDateRun(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	logs := []Log{
		{UserId: 7, ChannelId: 4, Type: LogTypeConsume, Quota: 10, PromptTokens: 100, CompletionTokens: 9,
			CreatedAt: start + 1, RequestId: "conflict", ModelName: "image",
			Other: `{"billing_unit":"token","image_token_usage":{"image_input":70}}`},
		{UserId: 7, ChannelId: 4, Type: LogTypeConsume, Quota: 10, PromptTokens: 100,
			CreatedAt: start + 2, RequestId: "pruned", ModelName: "image"},
	}
	require.NoError(t, db.Create(&logs).Error)
	require.NoError(t, BuildBillingReportDay(t.Context(), start, "billing-test", "runner", nil, func(_ *Log, row *CustomerExportRow) {
		if row.RequestId == "conflict" {
			row.CustomerInputTokenBreakdown = &CustomerInputTokenBreakdown{InputImageTokens: common.GetPointer(int64(60))}
		}
	}))
	var old billingReportHead
	require.NoError(t, db.Where("start = ?", start).Take(&old).Error)
	require.NoError(t, db.Model(&billingReportGeneration{}).Where("id = ?", old.Generation).Update("detail_projection_version", 1).Error)
	require.NoError(t, db.Delete(&logs[1]).Error)
	_, err := MigrateHistoricalDailyReport(t.Context(), DailyReportScope{Start: start, Kind: DailyReportBilling}, "billing-test", "runner")
	require.ErrorIs(t, err, errDailyReportCoverageDecreased)

	var current billingReportHead
	require.NoError(t, db.Where("start = ?", start).Take(&current).Error)
	assert.Equal(t, old.Generation, current.Generation)
	var retry dailyReportRetry
	require.NoError(t, db.Where("start = ? AND kind = ?", start, DailyReportBilling).Take(&retry).Error)
	assert.True(t, retry.CoverageIssue)
	assert.Greater(t, retry.RetryAt, common.GetTimestamp())
	next := start + billingReportDaySeconds
	require.NoError(t, db.Create(&[]billingReportRebuild{
		{Start: start, RequestedAt: 1}, {Start: next, RequestedAt: 2},
	}).Error)
	today := start + 4*billingReportDaySeconds
	selected, _, due, _, err := NextDailyReportDay(t.Context(), today, today+1)
	require.NoError(t, err)
	assert.True(t, due)
	assert.Equal(t, next, selected)
}
