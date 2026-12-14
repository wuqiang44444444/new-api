package service

import (
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// The native image handler may need synthetic usage during settlement. Do not
// carry that usage into TPM, quota_data or the public log after pricing.
func projectImageLogMeter(other *model.LogOther, info *relaycommon.RelayInfo, result *billingexpr.TieredResult, summary *textQuotaSummary, tokens billingexpr.TokenParams) *billingexpr.TokenParams {

	if info.TieredBillingSnapshot != nil {
		if result == nil || result.BillingUnit != billingexpr.BillingUnitRequest || result.ImageCount == nil ||
			model.CustomerUsageFixedTierMeter(info.TieredBillingSnapshot.ExprString, result.MatchedTier) != model.BillingReconciliationModePerImage {
			return nil
		}
	} else {
		if _, ok := info.Request.(*dto.ImageRequest); !ok || !info.PriceData.UsePrice {
			return nil
		}
		n := info.PriceData.OtherRatios()["n"]
		if !(n >= 1 && n <= dto.MaxImageN && n == float64(int(n))) {
			return nil
		}
		other.SetPublic("image_count", int(n))
		other.SetPublic("billing_unit", billingexpr.BillingUnitRequest)
	}
	summary.PromptTokens, summary.CompletionTokens = 0, 0
	if result != nil {
		return &tokens
	}
	return nil
}
