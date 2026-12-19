package model

import (
	"fmt"
	"testing"

	"github.com/MoeForge/moego/base64"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestArkAudioFrozenTariffReplaysActualTierAndUsage(t *testing.T) {
	const expression = `service_tier == "fast" ?
	  tier("fast", p * 1.60 + c * 5.40 + cr * 0.32 + ai * 24 + ai_cr * 4.8) :
	  tier("default", p * 0.8 + c * 2.7 + cr * 0.16 + ai * 12 + ai_cr * 2.4)`
	const meter = `{"p":16,"c":2,"cr":68,"ai":232,"ai_cr":1268,"len":1584}`
	encoded := base64.StdEncoding.EncodeToString([]byte(expression))
	for _, tc := range []struct {
		name, status, tier, tokens string
		original                   int64
	}{
		{"actual default", "confirmed", "default", meter, 2928},
		{"actual fast", "confirmed", "fast", meter, 5856},
		{"unverified", "unverified", "default", "null", 0},
		{"missing tier", "confirmed", "", meter, 0},
		{"missing cache breakout", "confirmed", "default", `{"p":16,"c":2,"cr":68,"ai":232}`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			other := fmt.Sprintf(`{"billing_mode":"tiered_expr","billing_unit":"token","expr_b64":%q,"group_ratio":1,
			"contract_applicable":false,"statement_snapshot":{"quota_per_unit":500000},"matched_tier":%q,"service_tier":%q,"billing_usage_status":%q,"billing_tokens":%s,
			"model_precharged_quota":8000,"input_tokens_total":1584,"cache_tokens":1336}`, encoded, tc.tier, tc.tier, tc.status, tc.tokens)
			log := billingReconciliationLog{Type: LogTypeConsume, PromptTokens: 1584, CompletionTokens: 2, Quota: int(tc.original), Other: other}
			facts := loadCustomerExportFacts(other)
			parsed := parseBillingReconciliationLog(log)
			original, reason := replayCustomerOriginal(log, parsed)
			if tc.original == 0 {
				assert.NotEmpty(t, reason)
				return
			}
			require.Empty(t, reason)
			assert.Equal(t, tc.original, original)
			frozen := frozenChargeReplay(log, parsed, facts)
			require.Empty(t, frozen.Reason)
			assert.Equal(t, 1584.0, frozen.TokenInputs["p"]+frozen.TokenInputs["cr"]+frozen.TokenInputs["ai"]+frozen.TokenInputs["ai_cr"])
			assert.Equal(t, 68.0, frozen.TokenInputs["cr"])
			assert.Equal(t, 1268.0, frozen.TokenInputs["ai_cr"])
			assert.Equal(t, 2.0, frozen.TokenInputs["c"])
		})
	}
}
