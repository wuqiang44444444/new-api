package common

import "github.com/QuantumNous/new-api/pkg/billingexpr"

// ArkAudioBillingEvidence is request scoped and populated only by the direct
// Ark HTTP adapter path. It excludes raw request bodies and media.
type ArkAudioBillingEvidence struct {
	MayContainAudio   bool
	Delivered         bool
	Receipt           *ArkAudioBillingReceipt
	Reason            string
	UnappliedKeyDelta *int
}

type ArkAudioBillingReceipt struct {
	Tokens      billingexpr.TokenParams
	ServiceTier string
}

func (info *RelayInfo) UsesArkAudioBilling() bool {
	if info == nil || info.TieredBillingSnapshot == nil {
		return false
	}
	snapshot := info.TieredBillingSnapshot
	return billingexpr.UsedVarsByHash(snapshot.ExprString, snapshot.ExprHash)["ai_cr"]
}
