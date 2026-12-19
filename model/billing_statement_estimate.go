package model

import (
	"slices"
)

// Stable, customer-safe reasons for a missing estimate. These describe the
// settled evidence only; they never read current prices or change money.
const (
	BillingEstimateMissingContract  = "missing_contract"
	BillingEstimateMissingGroup     = "missing_group"
	BillingEstimateInvalidFacts     = "invalid_facts"
	BillingEstimateAuxiliaryCharge  = "auxiliary_charge"
	BillingEstimateAmountOutOfRange = "amount_out_of_range"
	BillingEstimateCombinationLimit = "combination_limit"
)

func billingStatementEstimateReasons(parsed parsedBillingReconciliationLog) []string {
	if parsed.unavailable {
		return []string{BillingEstimateInvalidFacts}
	}
	var reasons []string
	if parsed.discountRatio == nil || *parsed.discountRatio <= 0 {
		reasons = append(reasons, BillingEstimateMissingGroup)
	}
	if billingContractApplicableState(parsed) == combinationContractApplicableUnknown {
		reasons = append(reasons, BillingEstimateMissingContract)
	}
	if parsed.hasAuxiliaryCharge {
		reasons = append(reasons, BillingEstimateAuxiliaryCharge)
	}
	slices.Sort(reasons)
	return reasons
}

// An auxiliary charge blocks the official-price restore by itself; it is not
// a missing price. Rows carrying it are counted under the auxiliary-charge
// reason instead of the generic missing-price bucket, so messages name the
// actual blocker. A row with both reason classes is counted once per class.
func statementOriginalUnavailableReasons(parsed parsedBillingReconciliationLog) []string {
	reasons := billingStatementEstimateReasons(parsed)
	if parsed.originalReplayReason != "" && (len(reasons) == 0 ||
		(parsed.originalReplayReason != BillingOriginalReplayUnverified && parsed.originalReplayReason != BillingOriginalReplayMissingContext)) {
		return mergeBillingEstimateReasons(reasons, parsed.originalReplayReason)
	}
	if len(reasons) == 0 {
		return []string{billingOriginalQuotaNotRecorded}
	}
	return reasons
}

// Preserve all blockers in mixed aggregates, with deterministic output for
// frozen statements, comparisons and CSVs.
func mergeBillingEstimateReasons(target []string, source ...string) []string {
	for _, reason := range source {
		if !slices.Contains(target, reason) {
			target = append(target, reason)
		}
	}
	slices.Sort(target)
	return target
}
