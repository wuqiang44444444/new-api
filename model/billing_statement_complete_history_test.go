package model

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStatementHistoricalOpenAIInputEvidence(t *testing.T) {
	for _, tc := range []struct {
		name    string
		change  map[string]any
		total   int64
		unknown bool
	}{
		{name: "frozen text path", total: 1000},
		{name: "explicit anthropic wins", change: map[string]any{"usage_semantic": "anthropic"}, total: 1300},
		{name: "explicit total wins", change: map[string]any{"input_tokens_total": 1700}, total: 1700},
		{name: "invalid explicit total", change: map[string]any{"input_tokens_total": "invalid"}, unknown: true},
		{name: "invalid explicit semantic", change: map[string]any{"usage_semantic": 42}, unknown: true},
		{name: "no path", change: map[string]any{"request_path": nil}, unknown: true},
		{name: "no chain", change: map[string]any{"request_conversion": nil}, unknown: true},
		{name: "no billing path", change: map[string]any{"admin_info": nil}, unknown: true},
		{name: "Claude final override", change: map[string]any{"claude": true}, unknown: true},
		{name: "invalid Claude flag", change: map[string]any{"claude": "false"}, unknown: true},
		{name: "Claude conversion", change: map[string]any{"request_conversion": []string{"OpenAI Compatible", "Claude Messages"}}, unknown: true},
		{name: "OpenAI cache creation", change: map[string]any{"cache_creation_tokens": 10}, total: 1000},
		{name: "OpenAI zero creation", change: map[string]any{"cache_creation_tokens": 0}, total: 1000},
		{name: "cache exceeds input", change: map[string]any{"cache_tokens": 1001}, unknown: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			other := map[string]any{"request_path": "/v1/chat/completions", "request_conversion": []string{"OpenAI Compatible"}, "admin_info": map[string]any{"usage_billing_path": "upstream"}, "cache_tokens": 300, "group_ratio": 0.5}
			for k, v := range tc.change {
				if v == nil {
					delete(other, k)
				} else {
					other[k] = v
				}
			}
			raw, err := common.Marshal(other)
			require.NoError(t, err)
			row := CustomerBillingLogRow(&Log{Type: LogTypeConsume, ModelName: "any-customer-model", PromptTokens: 1000, Quota: 100, Other: string(raw)})
			assert.Equal(t, tc.unknown, row.InputTokensUnavailable)
			assert.Equal(t, tc.total, row.InputTokens)
			assert.EqualValues(t, 100, row.Quota)
			assert.Empty(t, row.RecordedOriginal)
		})
	}
}

func TestStatementRefundReferenceScanHonorsCancellation(t *testing.T) {
	db := setupBillingReconciliationTestDB(t)
	require.NoError(t, db.Create(&Log{UserId: 7, TokenId: 4, Type: LogTypeRefund, Other: `{"admin_info":{"original_preauth_log_id":1}}`}).Error)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	counts, err := countBillingStatementRefundReferences(ctx, 7, 4, []int64{1})
	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, counts, "a cancelled scan cannot certify reference uniqueness")
}
