package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
)

func TestUsageUpgradeProtectsVerifiedOutputAndAccounting(t *testing.T) {
	prior := &usageMetricsAcc{m: UsageAnalyticsMetrics{
		TotalCalls: 2, SuccessCalls: 2, InputTokens: 1000, OutputTokens: 300, GrossQuota: 1200,
		TokenDetails: map[string]int64{"image_input": 600, "image_output": 700},
	}}
	next := &usageMetricsAcc{m: UsageAnalyticsMetrics{
		TotalCalls: 2, SuccessCalls: 2, InputTokens: 1000, OutputTokens: 300, GrossQuota: 1200,
		TokenDetails:     map[string]int64{"image_input": 600, "image_output": 100},
		ActualImageCount: common.GetPointer(int64(1)), ActualImageCountMissingRows: 1,
		legacyImageInputAsOutput: 600,
	}}
	assert.Empty(t, retainedUsageDifference(next, prior, imageEvidenceUsageMeterVersion-1))
	assert.Equal(t, "token_submeter", retainedUsageDifference(next, prior, 0), "the exception belongs to a versioned raw-source rebuild")
	assert.Equal(t, "token_submeter", retainedUsageDifference(next, prior, imageEvidenceUsageMeterVersion), "confirmed output of the corrected meter must never be subtracted again")

	next.m.legacyImageInputAsOutput = 701
	assert.Equal(t, "token_submeter", retainedUsageDifference(next, prior, imageEvidenceUsageMeterVersion-1), "replay cannot subtract more than the frozen output")
	next.m.legacyImageInputAsOutput = 600
	next.m.TokenDetails["image_output"] = 99
	assert.Equal(t, "token_submeter", retainedUsageDifference(next, prior, imageEvidenceUsageMeterVersion-1), "known output cannot be removed")
	next.m.TokenDetails["image_output"] = 100
	next.m.GrossQuota--
	assert.Equal(t, "funding_amount", retainedUsageDifference(next, prior, imageEvidenceUsageMeterVersion-1), "money remains exact")
	next.m.GrossQuota++
	next.m.OutputTokens--
	assert.Equal(t, "usage_total_decreased", retainedUsageDifference(next, prior, imageEvidenceUsageMeterVersion-1), "the output total remains exact")
}
