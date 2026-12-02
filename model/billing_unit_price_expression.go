package model

import "github.com/QuantumNous/new-api/pkg/billingexpr"

// FrozenBillingPriceTier selects only the recorded tier and request-rule branch.
func FrozenBillingPriceTier(expression string, other map[string]any) (*billingexpr.DisplayProjection, *billingexpr.DisplayTier, map[string]billingexpr.TaskUsageFieldInfo) {
	rawRate, _ := other["usd_exchange_rate"].(map[string]any)
	frozenRate := billingexpr.ParseExchangeRateFact(rawRate)
	projection, err := billingexpr.DisplayProjectionForWithRate(expression, frozenRate)
	units := make(map[string]billingexpr.TaskUsageFieldInfo)
	if rawUnits, ok := other["usage_units"].(map[string]any); ok {
		for name, value := range rawUnits {
			if unit, ok := value.(string); ok {
				units[name] = billingexpr.TaskUsageFieldInfo{Unit: unit}
			}
		}
		projection, err = billingexpr.TaskDisplayProjectionForWithRate(expression, units, frozenRate)
	}
	if err != nil || projection.Status != billingexpr.DisplayStatusExact {
		return nil, nil, nil
	}
	tiers := projection.Tiers
	if len(projection.Rules) > 0 {
		if len(projection.Rules) != 1 {
			return nil, nil, nil
		}
		traces, _ := other["request_rules"].([]any)
		matches := 0
		for _, raw := range traces {
			trace, ok := raw.(map[string]any)
			if !ok || trace["cond"] != projection.Rules[0].Text {
				continue
			}
			matched, ok := trace["matched"].(bool)
			if !ok {
				return nil, nil, nil
			}
			for _, scenario := range projection.Scenarios {
				if scenario.Matched == matched {
					tiers = scenario.Tiers
					matches++
				}
			}
		}
		if matches != 1 {
			return nil, nil, nil
		}
	}
	matched, _ := other["matched_tier"].(string)
	var tier *billingexpr.DisplayTier
	for i := range tiers {
		if tiers[i].Label == matched {
			if tier != nil {
				return nil, nil, nil
			}
			tier = &tiers[i]
		}
	}
	if tier == nil {
		return nil, nil, nil
	}
	return projection, tier, units
}
