package model

import "encoding/json"

// BillingCacheWrites preserves observed tiers separately from historical totals.
// A nil quantity has no evidence. An observed zero remains present in JSON.
type BillingCacheWrites struct {
	Standard     *int64 `json:"standard,omitempty"`
	FiveMinutes  *int64 `json:"five_minutes,omitempty"`
	OneHour      *int64 `json:"one_hour,omitempty"`
	TwelveHours  *int64 `json:"twelve_hours,omitempty"`
	Unclassified int64  `json:"unclassified,omitempty"`
}

func observedBillingCacheWrites(other map[string]json.RawMessage, total, aggregate int64, aggregateKnown bool) *BillingCacheWrites {
	result := BillingCacheWrites{Unclassified: total}
	for _, tier := range []struct {
		key      string
		quantity **int64
	}{
		{"cache_creation_tokens_5m", &result.FiveMinutes},
		{"cache_creation_tokens_1h", &result.OneHour},
		{"cache_creation_tokens_12h", &result.TwelveHours},
	} {
		if count, ok := billingBreakdownNonNegativeInt(other[tier.key]); ok {
			if count > result.Unclassified {
				if total <= 0 {
					return nil
				}
				return &BillingCacheWrites{Unclassified: total}
			}
			*tier.quantity = &count
			result.Unclassified -= count
		}
	}
	if total == 0 && aggregateKnown {
		return zeroBillingCacheWrites()
	}
	claude, _ := billingReconciliationBool(other["claude"])
	if _, priced := billingReconciliationFloat(other["cache_creation_ratio"]); priced &&
		aggregateKnown && aggregate == total &&
		(result.FiveMinutes != nil || result.OneHour != nil || result.TwelveHours != nil ||
			billingBreakdownString(other["usage_semantic"]) == "openai" ||
			(claude && billingBreakdownString(other["usage_semantic"]) == "anthropic")) {
		standard := result.Unclassified
		result.Standard, result.Unclassified = &standard, 0
	}
	if result == (BillingCacheWrites{}) {
		return nil
	}
	return &result
}

func zeroBillingCacheWrites() *BillingCacheWrites {
	var zero int64
	return &BillingCacheWrites{Standard: &zero, FiveMinutes: &zero, OneHour: &zero, TwelveHours: &zero}
}
