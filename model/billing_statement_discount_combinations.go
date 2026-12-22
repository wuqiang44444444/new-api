package model

const (
	combinationContractApplicableYes     = "yes"
	combinationContractApplicableNo      = "no"
	combinationContractApplicableUnknown = "unknown"
	combinationContractUnrecorded        = "unrecorded"
)

func billingContractApplicableState(parsed parsedBillingReconciliationLog) string {
	if parsed.contractApplicableKnown && !parsed.contractApplicable && parsed.contractDiscountRatio != nil {
		return combinationContractApplicableUnknown
	}
	if parsed.contractDiscountRatio != nil && *parsed.contractDiscountRatio > 0 {
		return combinationContractApplicableYes
	}
	if parsed.contractApplicableKnown && !parsed.contractApplicable {
		return combinationContractApplicableNo
	}
	if parsed.contractEvidence || parsed.contractApplicableKnown || parsed.contractId > 0 || parsed.contractVersion > 0 || parsed.contractName != "" {
		return combinationContractApplicableUnknown
	}
	return combinationContractUnrecorded
}
