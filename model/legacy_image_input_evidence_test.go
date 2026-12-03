package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLegacyImageInputUsesHistoricalWriterEvidenceInUsageAndBilling(t *testing.T) {
	for _, tc := range []struct {
		name, path, semantic, billingPath, extra string
		recorded, normalized                     int64
		want                                     bool
	}{
		{"native edit", "/v1/images/edits", "openai", "upstream", "", 800, 800, true},
		{"native Gemini", "/v1beta/models/gemini:streamGenerateContent", "gemini", "billing-usage-gemini", "", 800, 850, true},
		{"older Gemini chat without billing unit", "/v1/chat/completions", "gemini", "billing-usage-gemini", "", 800, 850, true},
		{"unproven early Gemini responses", "/v1/responses", "gemini", "billing-usage-gemini", "", 800, 850, false},
		{"wrong writer", "/v1/images/edits", "openai", "estimate", "", 800, 800, false},
		{"unproven route", "/v1/images/generations", "openai", "upstream", "", 800, 800, false},
		{"explicit conflict", "/v1/images/edits", "openai", "upstream", `,"image_token_usage":{"image_input_invalid":true}`, 800, 800, false},
		{"billing meter present", "/v1/images/edits", "openai", "upstream", `,"billing_tokens":{}`, 800, 800, false},
		{"unrelated billing unit", "/v1/images/edits", "openai", "upstream", `,"billing_unit":"request"`, 800, 800, false},
		{"exceeds original", "/v1/images/edits", "openai", "upstream", "", 299, 800, false},
		{"exceeds normalized", "/v1beta/models/gemini:generateContent", "gemini", "billing-usage-gemini", "", 800, 299, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := common.Marshal(map[string]any{
				"request_path": tc.path, "usage_semantic": tc.semantic, "image": true, "image_ratio": 1, "image_output": 300,
				"admin_info": map[string]any{"usage_billing_path": tc.billingPath},
			})
			require.NoError(t, err)
			raw = append(append(raw[:len(raw)-1], tc.extra...), '}')
			row := usageLogRow{fact: billingReconciliationLog{Type: LogTypeConsume, Other: string(raw)}}
			require.NoError(t, common.Unmarshal(raw, &row.other))
			row.parsed.recordedInputTokens, row.parsed.inputTokens = tc.recorded, tc.normalized
			usage, oldOutput := usageImageTokenDetails(row)
			var other map[string]any
			require.NoError(t, common.Unmarshal(raw, &other))
			bill := CustomerExportRow{EventType: "consume", RequestCount: 1, BillingMode: BillingReconciliationModeToken, InputTokens: tc.normalized}
			bill.FreezeStatementInputTokens(other, tc.recorded)
			if tc.want {
				assert.EqualValues(t, 300, usage["image_input"])
				assert.EqualValues(t, 300, oldOutput)
				require.NotNil(t, bill.CustomerInputTokenBreakdown.InputImageTokens)
				assert.EqualValues(t, 300, *bill.CustomerInputTokenBreakdown.InputImageTokens)
			} else {
				assert.NotContains(t, usage, "image_input")
				assert.Zero(t, oldOutput)
				assert.Nil(t, bill.CustomerInputTokenBreakdown.InputImageTokens)
			}
			assert.NotContains(t, usage, "image_output")
			assert.Nil(t, bill.CustomerInputTokenBreakdown.InputTextTokens)
		})
	}
}

func TestLegacyGeminiEstimateExplainsOldOutputWithoutPublishingMeasuredInput(t *testing.T) {
	const raw = `{"request_path":"/v1beta/models/gemini:generateContent","usage_semantic":"gemini","image":true,"image_ratio":1,"image_output":300,"billing_unit":"token","admin_info":{"usage_billing_path":"billing-usage-gemini-estimated","local_count_tokens":true}}`
	row := usageLogRow{fact: billingReconciliationLog{Type: LogTypeConsume, Other: raw}}
	require.NoError(t, common.UnmarshalJsonStr(raw, &row.other))
	row.parsed.recordedInputTokens, row.parsed.inputTokens = 800, 800
	row.imageTokenDetails, row.legacyImageInputAsOutput = usageImageTokenDetails(row)

	var published UsageAnalyticsMetrics
	usageRowTokens(row, &published)
	assert.EqualValues(t, 800, published.InputTokens)
	assert.NotContains(t, published.TokenDetails, "image_input")
	assert.NotContains(t, published.TokenDetails, "image_output")
	assert.EqualValues(t, 1, published.ImageInputMissingRows)
	assert.EqualValues(t, 1, published.ImageOutputMissingRows)

	old := &usageMetricsAcc{m: UsageAnalyticsMetrics{InputTokens: 800, TokenDetails: map[string]int64{"image_output": 300}}}
	replayed := &usageMetricsAcc{m: published}
	assert.Empty(t, retainedUsageDifference(replayed, old, 10))
	assert.Equal(t, "token_submeter", retainedUsageDifference(replayed, old, usageReportMeterVersion))

	var other map[string]any
	require.NoError(t, common.UnmarshalJsonStr(raw, &other))
	bill := CustomerExportRow{EventType: "consume", RequestCount: 1, BillingMode: BillingReconciliationModeToken, InputTokens: 800}
	bill.FreezeStatementInputTokens(other, 800)
	assert.Nil(t, bill.CustomerInputTokenBreakdown.InputImageTokens)
}
