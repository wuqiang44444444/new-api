package dto

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClaudeBillingUsageRetainsReportedThinkingAcrossSnapshots(t *testing.T) {
	reported := 4
	current := &ClaudeUsage{InputTokens: 7, OutputTokens: 10, OutputTokensDetails: &ClaudeOutputTokensDetails{ThinkingTokens: &reported}}
	snapshot := NewClaudeMessagesBillingUsage(current)
	require.NotNil(t, snapshot)
	cloned := CloneBillingUsage(snapshot)
	require.NotNil(t, cloned.ClaudeUsage.OutputTokensDetails)
	*cloned.ClaudeUsage.OutputTokensDetails.ThinkingTokens = 1
	assert.Equal(t, 4, snapshot.ClaudeUsage.GetThinkingTokens())
	assert.Equal(t, 4, current.GetThinkingTokens())

	for _, later := range []*ClaudeUsage{
		{OutputTokens: 12},
		{OutputTokens: 15, OutputTokensDetails: &ClaudeOutputTokensDetails{}},
	} {
		current = MergeClaudeUsageNonZero(current, later)
		assert.Equal(t, later.OutputTokens, current.OutputTokens)
		assert.Equal(t, 4, current.GetThinkingTokens())
	}
	zero := 0
	correction := &ClaudeUsage{OutputTokensDetails: &ClaudeOutputTokensDetails{ThinkingTokens: &zero}}
	corrected := MergeClaudeUsageNonZero(current, correction)
	zero = 2
	frozen := NewClaudeMessagesBillingUsage(corrected)
	require.NotNil(t, frozen)
	tokens, present := frozen.ClaudeUsage.ReportedThinkingTokens()
	assert.True(t, present)
	assert.Zero(t, tokens)
	canonical, ok := frozen.CanonicalUsage()
	require.True(t, ok)
	assert.Equal(t, 15, canonical.CompletionTokens, "thinking is already included in the upstream output total")
}
