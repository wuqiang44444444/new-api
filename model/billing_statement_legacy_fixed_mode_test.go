package model

import (
	"encoding/base64"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestHistoricalFixedTierRequiresUniqueSettledPrice(t *testing.T) {
	const fixed = `param("kind") == "text" ? tier("text", 90000) : tier("reference", 45000 + param("references") * 3000)`
	for _, tc := range []struct {
		name, expression, tier, extra, wantMode string
		quota                                   int
	}{
		{"fixed matched branch", fixed, "text", "", BillingReconciliationModePerCall, 45000},
		{"amount mismatch", fixed, "text", "", BillingReconciliationModeUnknown, 45001},
		{"request dependent price", fixed, "reference", "", BillingReconciliationModeUnknown, 22500},
		{"unknown matched branch", fixed, "missing", "", BillingReconciliationModeUnknown, 45000},
		{"ambiguous tier", `param("kind") == "text" ? tier("text", 90000) : tier("text", 90000)`, "text", "", BillingReconciliationModeUnknown, 45000},
		{"missing contract state", fixed, "text", "", BillingReconciliationModeUnknown, 45000},
		{"conflicting recorded original", fixed, "text", `,"admin_info":{"statement_original_quota":45001}`, BillingReconciliationModeUnknown, 45000},
		{"conflicting frozen mode", fixed, "text", `,"statement_snapshot":{"billing_mode":"per_second"}`, BillingReconciliationModeUnknown, 45000},
		{"funding fallback", fixed, "text", `,"admin_info":{"statement_funding_adjustment_failed":true}`, BillingReconciliationModeUnknown, 45000},
		{"saturation marker", fixed, "text", `,"admin_info":{"quota_saturation":{"direction":"high"}}`, BillingReconciliationModeUnknown, 45000},
		{"auxiliary charge", fixed, "text", `,"fee_quota":0`, BillingReconciliationModeUnknown, 45000},
		{"explicit image quantity", fixed, "text", `,"image_count":2`, BillingReconciliationModeUnknown, 45000},
		{"token pricing", `param("kind") == "text" ? tier("text", p * 90000) : tier("reference", p * 45000)`, "text", "", BillingReconciliationModeToken, 45000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			expr := base64.StdEncoding.EncodeToString([]byte(tc.expression))
			contract := `,"contract_applicable":false`
			if tc.name == "missing contract state" {
				contract = ""
			}
			log := billingReconciliationLog{UserId: 7, Type: LogTypeConsume, Quota: tc.quota, PromptTokens: 1,
				Other: fmt.Sprintf(`{"billing_mode":"tiered_expr","billing_unit":"token","expr_b64":%q,"matched_tier":%q,"group_ratio":1%s%s}`, expr, tc.tier, contract, tc.extra)}
			assert.Equal(t, tc.wantMode, parseBillingReconciliationLog(log).billingMode)
		})
	}
}
