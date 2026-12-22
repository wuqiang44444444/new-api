package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestStatementDoesNotTreatZeroFixedPriceAsEvidenceForChargedTasks(t *testing.T) {
	for _, tc := range []struct {
		name, other, mode string
		quota, tokens     int
	}{
		{"unclassified charged task", `{"task_id":"t","model_price":0,"admin_info":{"statement_snapshot":{"billing_mode":"per_call"}}}`, "unknown", 80, 0},
		{"measured token task", `{"task_id":"t","model_price":0}`, "token", 80, 100},
		{"positive fixed price", `{"task_id":"t","model_price":1}`, "per_call", 80, 0},
		{"free explicit per call", `{"task_id":"t","model_price":0,"admin_info":{"statement_snapshot":{"billing_mode":"per_call"}}}`, "per_call", 0, 0},
		{"native free token", `{"model_price":0,"model_ratio":1}`, "token", 0, 0},
		{"explicit token fact", `{"task_id":"t","model_price":0,"admin_info":{"statement_snapshot":{"billing_mode":"token"}}}`, "token", 80, 0},
		{"explicit duration with informational tokens", `{"task_id":"t","model_price":0,"admin_info":{"statement_snapshot":{"billing_mode":"per_second"}}}`, "per_second", 80, 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parsed := parseBillingReconciliationLog(billingReconciliationLog{Type: LogTypeRefund, Quota: tc.quota, CompletionTokens: tc.tokens, Other: tc.other})
			assert.Equal(t, tc.mode, parsed.billingMode)
		})
	}
}

func TestBillingStatementCountsExplicitTaskRefundsSeparatelyFromAdjustments(t *testing.T) {
	for _, tc := range []struct {
		event        string
		wantRefunded int64
	}{
		{event: "refund", wantRefunded: 1},
		{event: "customer_refund", wantRefunded: 1},
		{event: "adjustment", wantRefunded: 0},
		{event: "", wantRefunded: 0},
	} {
		t.Run(tc.event, func(t *testing.T) {
			log := billingReconciliationLog{Type: LogTypeRefund, Quota: 50, Other: `{"task_id":"task","model_price":1,"actual_quota":0,"pre_consumed_quota":50,"task_billing_event":"` + tc.event + `"}`}
			assert.Equal(t, tc.wantRefunded == 0, isProviderTaskUsageAdjustment(log))
		})
	}
}
