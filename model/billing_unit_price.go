package model

import (
	"math"

	"github.com/QuantumNous/new-api/common"
)

// BillingUnitPrice is a recorded USD rate and its quantity basis, before discounts.
type BillingUnitPrice struct {
	Label string  `json:"label"`
	Unit  string  `json:"unit"`
	Price float64 `json:"unit_price_usd"`
	Basis int     `json:"unit_price_quantity"`
}

func (row CustomerExportRow) BillingUnitPrices() []BillingUnitPrice {
	if row.ImageTaskFullyRefunded {
		if row.ImagePrecharge == nil || row.ImagePrecharge.UnitPriceUSD == nil || !validBillingUnitPrice(*row.ImagePrecharge.UnitPriceUSD) {
			return nil
		}
		price := *row.ImagePrecharge.UnitPriceUSD
		if row.BillingMode == BillingReconciliationModePerImage {
			return []BillingUnitPrice{{"Precharge price per image", "image", price, 1}}
		}
		return []BillingUnitPrice{{"Precharge price per request", "request", price, 1}}
	}
	if len(row.RecordedUnitPrices) != 0 {
		return row.RecordedUnitPrices
	}
	if row.ExplanationStatus != "available" || row.PriceConversionBasis == "frozen_quota_conversion" || row.BillingLineItems == "" {
		return nil
	}
	var lines []struct {
		Label string   `json:"label"`
		Unit  string   `json:"unit"`
		Price *float64 `json:"unit_price_usd"`
		Basis int      `json:"unit_price_quantity"`
	}
	if common.UnmarshalJsonStr(row.BillingLineItems, &lines) != nil {
		return nil
	}
	var prices []BillingUnitPrice
	for _, line := range lines {
		if line.Price == nil || !validBillingUnitPrice(*line.Price) || line.Label == "" || line.Unit == "" || line.Basis <= 0 {
			continue
		}
		prices = append(prices, BillingUnitPrice{line.Label, line.Unit, *line.Price, line.Basis})
	}
	return prices
}

func frozenNativeTokenUnitPrices(facts customerExportFacts, parsed parsedBillingReconciliationLog) []BillingUnitPrice {
	if parsed.billingMode != BillingReconciliationModeToken || parsed.hasExpression || parsed.unavailable {
		return nil
	}
	denomination, _ := billingReconciliationFloat(facts.snapshot["quota_per_unit"])
	if parsed.isChannelTest {
		denomination = 0
		if test := parsed.testPricing; test != nil && test.Version == 1 && test.Mode == upstreamTestPricingModeRatio &&
			test.Status == upstreamTestPricingStatusSettled && test.OriginalQuota != nil {
			denomination = test.QuotaPerUnit
		}
	}
	ratio, known := facts.frozenRate("model_ratio")
	if !known || !(denomination > 0) || !validBillingUnitPrice(denomination) {
		return nil
	}
	inputPrice := ratio * 1_000_000 / denomination
	if !validBillingUnitPrice(inputPrice) {
		return nil
	}
	prices := []BillingUnitPrice{{"Input", "token", inputPrice, 1_000_000}}
	for _, part := range []struct{ label, key string }{
		{"Output", "completion_ratio"}, {"Cache Read", "cache_ratio"}, {"Cache Write", "cache_creation_ratio"},
		{"Cache Write (5m)", "cache_creation_ratio_5m"}, {"Cache Write (1h)", "cache_creation_ratio_1h"},
		{"Cache Write (12h)", "cache_creation_ratio_12h"},
	} {
		if factor, ok := facts.frozenRate(part.key); ok && validBillingUnitPrice(inputPrice*factor) {
			prices = append(prices, BillingUnitPrice{part.label, "token", inputPrice * factor, 1_000_000})
		}
	}
	if image, _ := billingReconciliationBool(facts.other["image"]); image {
		if factor, ok := facts.frozenRate("image_ratio"); ok && validBillingUnitPrice(inputPrice*factor) {
			prices = append(prices, BillingUnitPrice{"Image In", "token", inputPrice * factor, 1_000_000})
		}
	}
	if audio, _ := billingReconciliationBool(facts.other["audio_input_seperate_price"]); audio {
		if price, ok := facts.frozenRate("audio_input_price"); ok {
			prices = append(prices, BillingUnitPrice{"Audio In", "token", price, 1_000_000})
		}
	}
	return prices
}

func (facts customerExportFacts) frozenRate(key string) (float64, bool) {
	raw := facts.raw(key)
	rate, known := billingReconciliationFloat(raw)
	return rate, known && string(raw) != "null" && validBillingUnitPrice(rate)
}

func validBillingUnitPrice(price float64) bool {
	return price >= 0 && !math.IsInf(price, 0)
}
