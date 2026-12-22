package model

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBillingBreakdownInputTokensRequiresReliableSemantic(t *testing.T) {
	var other map[string]json.RawMessage
	require.NoError(t, common.UnmarshalJsonStr(`{"claude":true,"cache_tokens":100}`, &other))

	tokens, ok := billingBreakdownInputTokens(
		billingStatementBreakdownLog{PromptTokens: 500},
		other,
		100,
		0,
	)
	assert.False(t, ok, "request format alone must not be treated as Anthropic billing semantics")
	assert.Zero(t, tokens)
}
