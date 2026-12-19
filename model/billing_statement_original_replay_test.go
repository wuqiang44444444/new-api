package model

import (
	"encoding/base64"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCustomerOriginalReplayRejectsMissingOrConflictingSettlementEvidence(t *testing.T) {
	expr := base64.StdEncoding.EncodeToString([]byte(`tier("base", p * 2 + cc * 2.5 + cc1h * 4)`))
	prefix := fmt.Sprintf(`"billing_mode":"tiered_expr","billing_unit":"token","expr_b64":%q,"matched_tier":"base","group_ratio":1,"contract_discount":0.75,"usage_semantic":"anthropic","cache_tokens":0,`, expr)
	for _, tc := range []struct {
		name, suffix, reason string
		quota                int
	}{
		{"missing cache split", `"cache_creation_tokens":10`, BillingOriginalReplayMissingUsage, 75},
		{"charge mismatch", `"cache_creation_tokens":0`, BillingOriginalReplayMismatch, 76},
		{"settlement fell back to hold", `"cache_creation_tokens":0,"admin_info":{"statement_funding_adjustment_failed":true}`, BillingOriginalReplayUnverified, 75},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log := billingReconciliationLog{UserId: 7, Type: LogTypeConsume, PromptTokens: 100, Quota: tc.quota,
				Other: "{" + prefix + tc.suffix + "}"}
			parsed := parseBillingReconciliationLog(log)
			applyCustomerOriginalReplay(log, &parsed)
			_, ok := customerStatementOriginalQuota(log, parsed)
			assert.False(t, ok)
			assert.Equal(t, tc.reason, parsed.originalReplayReason)
		})
	}
}

func TestBatchStatementOriginalRequiresFrozenConversionAndMatchingCharge(t *testing.T) {
	job := BatchJob{Id: "batch_example", LineCount: 2,
		FrozenSnapshot: BillingText(`{"quota_per_unit":500000,"group_ratio":0.75}`)}
	calc := `{"version":1,"quota":89831,"steps":[{"op":"batch_conversion","inputs":["239548","1000000","500000","0.75"],"result":"89830.5"}]}`
	lines := []BatchJobLine{
		{JobId: job.Id, Status: "completed", ModelQuota: 89831, FinalQuota: 89831, CalculationVersion: 1, Calculation: BillingText(calc)},
		{JobId: job.Id, Status: "failed"},
	}
	original, ok := BatchStatementOriginalQuota(&job, lines, 89831)
	require.True(t, ok)
	assert.EqualValues(t, 119774, original)
	_, ok = BatchStatementOriginalQuota(&job, lines, 89830)
	assert.False(t, ok)
	lines[0].QuotaClamp = "present"
	_, ok = BatchStatementOriginalQuota(&job, lines, 89831)
	assert.False(t, ok)
}
