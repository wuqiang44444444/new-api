package model

import (
	"encoding/base64"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCustomerOriginalReplayOnlyPublishesUniqueSettlementSolution(t *testing.T) {
	for _, tc := range []struct {
		name, expression string
		charge, tokens   int
		want             string
	}{
		{"unique", `tier("base", p * 0.25 + cr * 0.025 + c * 1.5 + img_o * 30)`, 11737, 1056, "15860"},
		{"no matching value", `tier("base", p * 0.25 + cr * 0.025 + c * 1.5 + img_o * 30)`, 11738, 1056, ""},
		{"multiple values match", `tier("base", c * 2 + img_o * 2)`, 2, 3, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scanned := customerExportScanRow{
				UserId: 7, Type: LogTypeConsume, Quota: tc.charge, PromptTokens: 162, CompletionTokens: tc.tokens,
				Other: fmt.Sprintf(`{"billing_mode":"tiered_expr","expr_b64":%q,"matched_tier":"base","billing_unit":"token","group_ratio":1,"contract_discount":0.74,"usage_semantic":"gemini","cache_tokens":0,"request_path":"/v1beta/models/fixture:generateContent"}`,
					base64.StdEncoding.EncodeToString([]byte(tc.expression))),
			}
			fact := billingReconciliationLog{UserId: scanned.UserId, Type: scanned.Type, Quota: scanned.Quota,
				PromptTokens: scanned.PromptTokens, CompletionTokens: scanned.CompletionTokens, Other: scanned.Other}
			parsed := parseBillingReconciliationLog(fact)
			applyCustomerOriginalReplay(fact, &parsed)
			row := buildCustomerExportRow(scanned, fact, parsed)
			assert.Equal(t, tc.want, row.RecordedOriginal)
			assert.EqualValues(t, tc.charge, row.Quota)
			if tc.want == "" {
				assert.Nil(t, row.DerivedOutputImageTokens)
				return
			}
			require.NotNil(t, row.DerivedOutputImageTokens)
			assert.Equal(t, 1056, *row.DerivedOutputImageTokens)
			assert.Equal(t, customerOriginalUniqueSettlement, row.OriginalSource)
		})
	}
}
