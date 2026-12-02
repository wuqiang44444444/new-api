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
	assert.True(t, coversRetainedUsage(next, prior, true))
	assert.False(t, coversRetainedUsage(next, prior, false), "the exception belongs to a versioned raw-source rebuild")

	next.m.TokenDetails["image_output"] = 99
	assert.False(t, coversRetainedUsage(next, prior, true), "known output cannot be removed")
	next.m.TokenDetails["image_output"] = 100
	next.m.GrossQuota--
	assert.False(t, coversRetainedUsage(next, prior, true), "money remains exact")
	next.m.GrossQuota++
	next.m.OutputTokens--
	assert.False(t, coversRetainedUsage(next, prior, true), "the output total remains exact")
}
