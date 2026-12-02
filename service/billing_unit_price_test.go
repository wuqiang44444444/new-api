package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBillingUnitPricesUseSettlementDenominationAndKnownCacheRates(t *testing.T) {
	log := model.Log{
		Type: model.LogTypeConsume, PromptTokens: 1000, CompletionTokens: 50, Quota: 1000,
		Other: `{"model_ratio":1,"completion_ratio":2,"group_ratio":1,"contract_applicable":false,"cache_tokens":200,"cache_ratio":0.5,"cache_read_tokens_reported":true,"usage_semantic":"openai","admin_info":{"statement_snapshot":{"quota_per_unit":500000}}}`,
	}
	for _, exportDenomination := range []float64{500000, 1000000} {
		row := model.CustomerBillingLogRow(&log)
		attachCustomerExportBillingExplanation(&log, &row, exportDenomination)
		assert.Equal(t, "输入: 2 USD / 1000000 Token | 输出: 4 USD / 1000000 Token | 缓存读取: 1 USD / 1000000 Token",
			csvBillingUnitPrices("zh", row.BillingUnitPrices()))
	}
	log.Other = `{"model_ratio":1,"group_ratio":1,"contract_applicable":false,"cache_tokens":0}`
	log.CompletionTokens = 0
	row := model.CustomerBillingLogRow(&log)
	attachCustomerExportBillingExplanation(&log, &row, 1000000)
	assert.Empty(t, row.BillingUnitPrices(), "historical denomination must not come from export settings")
}

func TestBillingStatementSummaryExportsOnlyUniformProvenUnitPrices(t *testing.T) {
	db := setupVersionServiceTestDB(t)
	setupCustomerExportServiceTest(t)
	require.NoError(t, db.AutoMigrate(&model.SystemTask{}, &model.SystemTaskLock{}))
	const channelID = 77
	require.NoError(t, db.Create(&model.Channel{Id: channelID, Name: "price fixture"}).Error)
	start := time.Date(2026, 9, 7, 0, 0, 0, 0, billingExportTimezone()).Unix()
	const price2 = `{"model_price":2,"group_ratio":1,"contract_applicable":false,"admin_info":{"statement_snapshot":{"billing_mode":"per_call","quota_per_unit":500000},"statement_original_quota":1000000}}`
	const price3 = `{"model_price":3,"group_ratio":1,"contract_applicable":false,"admin_info":{"statement_snapshot":{"billing_mode":"per_call","quota_per_unit":500000},"statement_original_quota":1500000}}`
	require.NoError(t, db.Create(&[]model.Log{
		{UserId: 42, ChannelId: channelID, TokenId: 7, TokenName: "key", ModelName: "uniform", CreatedAt: start + 1, Type: model.LogTypeConsume, Quota: 1000000, Other: price2},
		{UserId: 42, ChannelId: channelID, TokenId: 7, TokenName: "key", ModelName: "uniform", CreatedAt: start + 2, Type: model.LogTypeConsume, Quota: 1000000, Other: price2},
		{UserId: 42, ChannelId: channelID, TokenId: 7, TokenName: "key", ModelName: "mixed", CreatedAt: start + 3, Type: model.LogTypeConsume, Quota: 1000000, Other: price2},
		{UserId: 42, ChannelId: channelID, TokenId: 7, TokenName: "key", ModelName: "mixed", CreatedAt: start + 4, Type: model.LogTypeConsume, Quota: 1500000, Other: price3},
		{UserId: 42, ChannelId: channelID, TokenId: 7, TokenName: "key", ModelName: "partial", CreatedAt: start + 5, Type: model.LogTypeConsume, Quota: 1000000, Other: price2},
		{UserId: 42, ChannelId: channelID, TokenId: 7, TokenName: "key", ModelName: "partial", CreatedAt: start + 6, Type: model.LogTypeConsume, Quota: 1000000, Other: `{"statement_snapshot":{"billing_mode":"per_call"}}`},
	}).Error)
	publishBillingExportTestDay(t, start)
	ctx, _, err := model.ResolveBillingReport(context.Background(), start, start+86399, "")
	require.NoError(t, err)
	statement, err := model.GetBillingCustomerStatement(ctx, 42, start, start+86399, "api_key", 0, "", "")
	require.NoError(t, err)
	scope := customerExportScopeColumns{fieldVersion: billingUnitPriceExportFieldVersion, QuotaPerUnit: common.QuotaPerUnit, Currency: "USD", CurrencyRate: 1}
	_, paths, count, err := writeCustomerExportSummaryCsv(t.TempDir(), scope, "zh", statement)
	require.NoError(t, err)
	require.EqualValues(t, 3, count)
	records := readEstimateCsv(t, paths[0])
	prices := map[string]string{}
	for _, record := range records[1:] {
		fields := reconciliationTestCells(t, billingUnitPriceColumns(customerSummaryColumns, scope.fieldVersion), record)
		prices[fields["model"]] = fields["unit_price"]
	}
	want := map[string]string{"uniform": "模型单价: 2 USD / 1 次", "mixed": "见逐笔明细", "partial": "见逐笔明细"}
	assert.Equal(t, want, prices)
	upstream, err := model.GetUpstreamSummaryPage(ctx, start, start+86399, start, model.UpstreamSummaryPageFilter{
		Level: "models", ChannelID: channelID, Page: 1, PageSize: 10,
	})
	require.NoError(t, err)
	require.Len(t, upstream.Models, 3)
	upstreamPrices := make(map[string]string, len(upstream.Models))
	for _, row := range upstream.Models {
		upstreamPrices[row.ProviderModel] = csvStatementSummaryUnitPrice("zh", row.UnitPrices)
	}
	assert.Equal(t, want, upstreamPrices)
}
