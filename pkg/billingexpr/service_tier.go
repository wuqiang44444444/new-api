package billingexpr

// ValidServiceTier identifies the online per-token price tiers the host may
// resolve from a trusted provider receipt.
func ValidServiceTier(tier string) bool {
	return tier == "default" || tier == "fast" || tier == "flex"
}

// EstimateOnlineTier evaluates the possible effective service tiers. The
// reservation must cover both endpoint defaults and provider fallback.
func EstimateOnlineTier(expression, hash string, tokens TokenParams, input RequestInput, requestedTier string) (float64, TraceResult, error) {
	if !UsedVarsByHash(expression, hash)["service_tier"] {
		return RunExprByHashWithRequest(expression, hash, tokens, input)
	}
	tiers := []string{"default", "fast", "flex"}
	switch requestedTier {
	case "default", "flex":
		tiers = []string{requestedTier}
	case "fast":
		tiers = []string{"default", "fast"}
	}
	var highest float64
	var matched TraceResult
	for i, tier := range tiers {
		input.ServiceTier = tier
		cost, trace, err := RunExprByHashWithRequest(expression, hash, tokens, input)
		if err != nil {
			return 0, TraceResult{}, err
		}
		if i == 0 || cost > highest {
			highest, matched = cost, trace
		}
	}
	return highest, matched, nil
}
