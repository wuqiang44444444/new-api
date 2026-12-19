package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExportCacheTiersPreserveObservedUsage(t *testing.T) {
	anonymous := parseBillingReconciliationLog(billingReconciliationLog{Type: LogTypeConsume, Other: `{"cache_write_tokens":9}`})
	require.NotNil(t, anonymous.cacheWrite.tiers)
	assert.Nil(t, anonymous.cacheWrite.tiers.Standard)
	assert.EqualValues(t, 9, anonymous.cacheWrite.tiers.Unclassified)

	claude := parseBillingReconciliationLog(billingReconciliationLog{Type: LogTypeConsume, Other: `{"claude":true,"usage_semantic":"anthropic","cache_creation_tokens":20,"cache_creation_ratio":1.25}`})
	require.NotNil(t, claude.cacheWrite.tiers.Standard)
	assert.EqualValues(t, 20, *claude.cacheWrite.tiers.Standard)
	assert.Zero(t, claude.cacheWrite.tiers.Unclassified)

	split := parseBillingReconciliationLog(billingReconciliationLog{Type: LogTypeConsume, Other: `{"usage_semantic":"openai","cache_creation_tokens":5,"cache_creation_ratio":1.25,"cache_creation_tokens_12h":12}`})
	require.NotNil(t, split.cacheWrite.tiers)
	assert.Nil(t, split.cacheWrite.tiers.Standard)
	assert.EqualValues(t, 12, *split.cacheWrite.tiers.TwelveHours)

	text := parseBillingReconciliationLog(billingReconciliationLog{Type: LogTypeConsume, Other: `{"usage_semantic":"openai","cache_creation_ratio":1.25,"cache_creation_tokens":17,"cache_creation_tokens_5m":0,"cache_creation_tokens_12h":12}`})
	require.NotNil(t, text.cacheWrite.tiers.FiveMinutes)
	assert.Zero(t, *text.cacheWrite.tiers.FiveMinutes)
	assert.EqualValues(t, 12, *text.cacheWrite.tiers.TwelveHours)
}
