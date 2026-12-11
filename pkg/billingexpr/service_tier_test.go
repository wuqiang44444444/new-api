package billingexpr

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHashlessLegacySnapshotKeepsAudioTariffIsolated(t *testing.T) {
	const legacy = `tier("base", p * 2)`
	const audio = `service_tier == "fast" ? tier("fast", ai_cr * 4.8) : tier("default", ai_cr * 2.4)`
	assert.False(t, UsedVarsByHash(legacy, "")["ai_cr"])
	assert.True(t, UsedVarsByHash(audio, "")["ai_cr"])

	cost, _, err := RunExprByHashWithRequest(legacy, "", TokenParams{P: 3}, RequestInput{})
	require.NoError(t, err)
	assert.Equal(t, 6.0, cost)

	cost, _, err = RunExprByHashWithRequest(audio, "", TokenParams{AICR: 100}, RequestInput{ServiceTier: "fast"})
	require.NoError(t, err)
	assert.Equal(t, 480.0, cost)
}

func TestOnlineTierReservationUsesOnlyPossibleProviderTiers(t *testing.T) {
	const expression = `service_tier == "fast" ? tier("fast", ai * 24) :
		service_tier == "flex" ? tier("flex", ai * 6) :
		tier("regular", ai * 12)`
	for _, tc := range []struct {
		tier string
		want float64
	}{
		{"default", 120}, {"flex", 60}, {"fast", 240}, {"", 240},
	} {
		cost, _, err := EstimateOnlineTier(expression, ExprHashString(expression), TokenParams{AI: 10}, RequestInput{}, tc.tier)
		require.NoError(t, err)
		assert.Equal(t, tc.want, cost, tc.tier)
	}
}
