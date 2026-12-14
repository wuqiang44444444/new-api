package model

import (
	"encoding/base64"
	"maps"
	"slices"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
)

func frozenUpstreamUnitPrices(item *UpstreamBillingDetailItem, fact billingReconciliationLog, parsed parsedBillingReconciliationLog) []BillingUnitPrice {
	if item.OriginalAmount == nil || fact.Type != LogTypeConsume || parsed.unavailable || parsed.imageTaskFullyRefunded ||
		item.Event == "task_create" || item.Event == "task_adjustment" {
		return nil
	}
	if item.TestPricing != nil && item.TestPricing.Status != "priced" {
		return nil
	}

	facts := loadCustomerExportFacts(fact.Other)
	if parsed.hasExpression {
		if item.TestPricing != nil && item.TestPricing.Mode != upstreamTestPricingModeTieredExpr {
			return nil
		}
		if parsed.billingMode == BillingReconciliationModePerImage && facts.string("billing_unit") == "request" {
			if item.BillableImageCount == nil || *item.BillableImageCount <= 0 {
				return nil
			}
			price, known := facts.frozenRate("fixed_price")
			if !known || !unitPriceMatchesOriginal(price, *item.BillableImageCount, facts.settlementDenomination(), item.OriginalExactQuota) {
				return nil
			}
			return []BillingUnitPrice{{"Image Generation", "image", price, 1}}
		}
		if !parsed.isChannelTest && item.FrozenReplay != nil && item.FrozenReplay.Reason == BillingOriginalReplayMismatch {
			return nil
		}
		return frozenUpstreamExpressionUnitPrices(facts)
	}
	if parsed.billingMode == BillingReconciliationModeToken {
		return frozenNativeTokenUnitPrices(facts, parsed)
	}
	if (parsed.billingMode != BillingReconciliationModePerCall && parsed.billingMode != BillingReconciliationModePerImage) || (item.Event != "call" && item.Event != "channel_test") {
		return nil
	}
	if item.TestPricing != nil && item.TestPricing.Mode != upstreamTestPricingModeFixedPrice {
		return nil
	}
	price, known := facts.frozenRate("model_price")
	if !known {
		return nil
	}
	denomination := facts.settlementDenomination()
	if test := parsed.testPricing; test != nil && test.QuotaPerUnit > 0 {
		denomination = test.QuotaPerUnit
	}
	if parsed.billingMode == BillingReconciliationModePerImage {
		if item.BillableImageCount == nil || !unitPriceMatchesOriginal(price, *item.BillableImageCount, denomination, item.OriginalExactQuota) {
			return nil
		}
		return []BillingUnitPrice{{"Image Generation", "image", price, 1}}
	}
	if !unitPriceMatchesOriginal(price, 1, denomination, item.OriginalExactQuota) {
		return nil
	}
	return []BillingUnitPrice{{"Model Price", "request", price, 1}}
}

func (facts customerExportFacts) settlementDenomination() float64 {
	if raw := facts.snapshot["quota_per_unit"]; len(raw) > 0 {
		denomination, _ := billingReconciliationFloat(raw)
		return denomination
	}
	// Fixed USD prices can be checked against the independently recorded original
	// under the legacy denomination. This fallback never supplies a token price.
	return historicalCustomerQuotaPerUnit
}

func unitPriceMatchesOriginal(price float64, count int64, denomination float64, rawOriginal string) bool {
	if denomination <= 0 || !validBillingUnitPrice(denomination) {
		return false
	}
	expected := decimal.NewFromFloat(price).Mul(decimal.NewFromFloat(denomination)).Mul(decimal.NewFromInt(count))
	original, err := decimal.NewFromString(rawOriginal)
	return err == nil && expected.Sub(original).Abs().LessThan(decimal.NewFromInt(1))
}

func frozenUpstreamExpressionUnitPrices(facts customerExportFacts) []BillingUnitPrice {
	if facts.duplicateRequestRules {
		return nil
	}
	expression, err := base64.StdEncoding.DecodeString(facts.string("expr_b64"))
	if err != nil {
		return nil
	}
	other := make(map[string]any)
	for _, key := range []string{"matched_tier", "usage_units", "request_rules", "usd_exchange_rate"} {
		if raw := facts.raw(key); len(raw) > 0 {
			var value any
			if common.Unmarshal(raw, &value) != nil {
				return nil
			}
			other[key] = value
		}
	}
	projection, tier, units := FrozenBillingPriceTier(string(expression), other)
	if tier == nil {
		return nil
	}
	labels := map[string]string{"p": "Input", "c": "Output", "cr": "Cache Read", "cc": "Cache Write", "cc1h": "Cache Write (1h)", "cc12h": "Cache Write (12h)", "img": "Image In", "img_cr": "Image Cache", "img_o": "Image Out", "ai": "Audio In", "ai_cr": "Audio Cache", "ao": "Audio Out"}
	var prices []BillingUnitPrice
	for _, key := range slices.Sorted(maps.Keys(tier.UnitPrices)) {
		unit, label := "token", labels[key]
		if len(units) != 0 {
			unit, label = units[key].Unit, key
		}
		price := tier.UnitPrices[key]
		if unit == "" || label == "" || !validBillingUnitPrice(price) {
			return nil
		}
		basis := 1
		if unit == "token" || unit == "token-hour" {
			basis = 1_000_000
		}
		prices = append(prices, BillingUnitPrice{label, unit, price, basis})
	}
	constant := tier.Constant
	if projection.ConstantCharge != nil {
		constant += *projection.ConstantCharge
	}
	if validBillingUnitPrice(constant) && (constant > 0 || len(prices) == 0 && (tier.HasConstant || projection.ConstantCharge != nil)) {
		label := "Additional charge"
		if len(prices) == 0 {
			label = "Model Price"
		}
		prices = append(prices, BillingUnitPrice{label, "request", constant, 1})
	}
	return prices
}
