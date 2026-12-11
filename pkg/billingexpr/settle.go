package billingexpr

import (
	"fmt"

	"github.com/QuantumNous/new-api/common"
)

// quotaConversion converts raw expression output to quota based on the
// expression version. This is the central dispatch point for future versions
// that may use a different conversion formula.
func quotaConversion(exprOutput float64, snap *BillingSnapshot) float64 {
	if snap.TaskUsageBilling {
		return exprOutput * snap.QuotaPerUnit
	}
	switch snap.ExprVersion {
	default: // v1: coefficients are $/1M tokens prices
		return exprOutput / 1_000_000 * snap.QuotaPerUnit
	}
}

// ComputeTieredQuota runs the Expr from a frozen BillingSnapshot against
// actual token counts and returns the settlement result.
func ComputeTieredQuota(snap *BillingSnapshot, params TokenParams) (TieredResult, error) {
	return ComputeTieredQuotaWithRequest(snap, params, RequestInput{})
}

func ComputeTieredQuotaWithRequest(snap *BillingSnapshot, params TokenParams, request RequestInput) (TieredResult, error) {
	if snap.TaskUsageBilling && UsesFixedPricingByHash(snap.ExprString, snap.ExprHash) {
		return TieredResult{}, fmt.Errorf("fixed pricing is not supported for task usage expressions")
	}
	request.ExchangeRate = snap.UsdExchangeRate
	cost, trace, err := RunExprByHashWithRequest(snap.ExprString, snap.ExprHash, params, request)
	if err != nil {
		return TieredResult{}, err
	}

	quotaBeforeGroup := quotaConversion(cost, snap)
	afterGroup, clamp := common.QuotaRoundChecked(quotaBeforeGroup * snap.GroupRatio)
	if trace.Calculation != nil {
		trace.Calculation.Add("quota_conversion", "quota", quotaBeforeGroup, cost, snap.QuotaPerUnit, expressionDivisor(snap.TaskUsageBilling))
		trace.Calculation.Add("group_ratio", "quota", quotaBeforeGroup*snap.GroupRatio, quotaBeforeGroup, snap.GroupRatio)
		trace.Calculation.Add("round", "quota", afterGroup, quotaBeforeGroup*snap.GroupRatio)
		trace.Calculation.Finish(afterGroup)
	}
	crossed := trace.MatchedTier != snap.EstimatedTier

	result := TieredResult{
		Calculation:            trace.Calculation,
		ImageCount:             trace.ImageCount,
		BillingUnit:            trace.BillingUnit,
		ServiceTier:            request.ServiceTier,
		FixedPrice:             trace.FixedPrice,
		ActualQuotaBeforeGroup: quotaBeforeGroup,
		ActualQuotaAfterGroup:  afterGroup,
		MatchedTier:            trace.MatchedTier,
		RequestRules:           trace.RequestRules,
		CrossedTier:            crossed,
		Clamp:                  clamp,
	}
	used := UsedVarsByHash(snap.ExprString, snap.ExprHash)
	if trace.BillingUnit == BillingUnitToken && (used["img_cr"] || used["img"] || used["img_o"] || used["ai_cr"]) {
		result.BillingTokens = &params
	}
	return result, nil
}
