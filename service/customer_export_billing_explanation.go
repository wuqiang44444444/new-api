package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// Export only the shared customer-safe explanation, never raw log metadata.
// Each ledger event stays one CSV row even when it has several price components.
func attachCustomerExportBillingExplanation(log *model.Log, row *model.CustomerExportRow, quotaPerUnit float64) {
	var other map[string]any
	defer func() { row.FreezeStatementInputTokens(other, int64(log.PromptTokens)) }()
	row.ExplanationStatus = "not_applicable"
	if row.ImageTaskFullyRefunded || log.Type != model.LogTypeConsume || (row.RequestCount == 0 && row.BillingMode != model.ArkCacheBillingMode) {
		return
	}
	row.ExplanationStatus = "unavailable"
	if common.UnmarshalJsonStr(log.Other, &other) != nil {
		return
	}
	row.MatchedTier, _ = other["matched_tier"].(string)
	if row.SettlementQuotaPerUnit > 0 {
		quotaPerUnit = row.SettlementQuotaPerUnit
	}
	lines := customerBillingLines(log, other, *row, quotaPerUnit)
	if len(lines) == 0 {
		return
	}
	type exportLine struct {
		customerBillingLine
		PriceQuantity int `json:"unit_price_quantity"`
	}
	safeLines := make([]exportLine, len(lines))
	for i, line := range lines {
		basis := 1
		if line.Unit == "token" || line.Unit == "token-hour" {
			basis = 1000000
		}
		safeLines[i] = exportLine{line, basis}
	}
	raw, err := common.Marshal(safeLines)
	if err != nil {
		return
	}
	row.BillingLineItems = string(raw)
	row.ExplanationStatus = "available"
	row.PriceConversionBasis = "recorded_usd_price"
	if expression, _ := other["expr_b64"].(string); row.BillingMode == model.BillingReconciliationModeToken && expression == "" {
		if row.SettlementQuotaPerUnit > 0 {
			row.PriceConversionBasis = "settlement_quota_conversion"
		} else {
			row.PriceConversionBasis = "frozen_quota_conversion"
		}
	}
}
