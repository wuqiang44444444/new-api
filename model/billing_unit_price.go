package model

import (
	"math"
	"slices"
	"sort"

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

func (row CustomerExportRow) summaryUnitPrices() []BillingUnitPrice {
	prices := row.BillingUnitPrices()
	if len(row.RecordedUnitPrices) != 0 {
		return nativeTokenSummaryRates(prices, row.OutputTokens, row.CacheReadTokens, row.CacheWriteTokens, row.CacheWrites)
	}
	return prices
}

func nativeTokenSummaryRates(prices []BillingUnitPrice, output, cacheRead, cacheWrite int64, tiers *BillingCacheWrites) []BillingUnitPrice {
	has := func(label string) bool {
		return slices.ContainsFunc(prices, func(price BillingUnitPrice) bool { return price.Label == label })
	}
	if output > 0 && !has("Output") || cacheRead > 0 && !has("Cache Read") {
		return nil
	}
	if tiers == nil {
		if cacheWrite > 0 && !has("Cache Write") {
			return nil
		}
		return prices
	}
	if tiers.Unclassified > 0 && !has("Cache Write") {
		return nil
	}
	for _, tier := range []struct {
		quantity *int64
		label    string
	}{
		{tiers.Standard, "Cache Write"}, {tiers.FiveMinutes, "Cache Write (5m)"},
		{tiers.OneHour, "Cache Write (1h)"}, {tiers.TwelveHours, "Cache Write (12h)"},
	} {
		if tier.quantity != nil && *tier.quantity > 0 && !has(tier.label) {
			return nil
		}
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

// billingUnitPriceSet carries at most one complete set of rates for a group.
// Missing evidence or different rates make the group ineligible for a quote.
type billingUnitPriceSet struct {
	Prices     []BillingUnitPrice `json:"prices,omitempty"`
	Incomplete bool               `json:"incomplete,omitempty"`
}

func (set *billingUnitPriceSet) observe(prices []BillingUnitPrice) {
	if set.Incomplete {
		return
	}
	if len(prices) == 0 {
		*set = billingUnitPriceSet{Incomplete: true}
		return
	}
	if slices.Equal(set.Prices, prices) {
		return
	}
	ordered := slices.Clone(prices)
	sort.Slice(ordered, func(i, j int) bool {
		a, b := ordered[i], ordered[j]
		if a.Label != b.Label {
			return a.Label < b.Label
		}
		if a.Unit != b.Unit {
			return a.Unit < b.Unit
		}
		if a.Basis != b.Basis {
			return a.Basis < b.Basis
		}
		return a.Price < b.Price
	})
	if len(set.Prices) == 0 {
		set.Prices = ordered
	} else if !slices.Equal(set.Prices, ordered) {
		*set = billingUnitPriceSet{Incomplete: true}
	}
}

func (set *billingUnitPriceSet) merge(other billingUnitPriceSet, hasRequests bool) {
	if other.Incomplete || len(other.Prices) != 0 || hasRequests {
		set.observe(other.Prices)
	}
}

func validBillingUnitPrice(price float64) bool {
	return price >= 0 && !math.IsInf(price, 0)
}
