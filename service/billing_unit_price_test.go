package service

import (
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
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
