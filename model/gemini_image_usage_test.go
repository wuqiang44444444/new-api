package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGeminiImageInputEvidence(t *testing.T) {
	for _, tt := range []struct {
		name, path, extra string
		current           bool
		want              *int64
		wrongOutput       int64
	}{
		{name: "legacy input", extra: `"image_ratio":1,"image_output":60`, want: common.GetPointer(int64(60)), wrongOutput: 60},
		{name: "legacy Responses input", path: "/v1/responses", extra: `"image_ratio":1,"image_output":60`, want: common.GetPointer(int64(60)), wrongOutput: 60},
		{name: "legacy native input", path: "/v1beta/models/deployment:generateContent", extra: `"image_ratio":1,"image_output":60`, want: common.GetPointer(int64(60)), wrongOutput: 60},
		{name: "current native stream", path: "/v1beta/models/deployment:streamGenerateContent", extra: `"image_ratio":1`, current: true, want: common.GetPointer(int64(80))},
		{name: "native count action excluded", path: "/v1beta/models/deployment:countTokens", extra: `"image_ratio":1,"image_output":60`},
		{name: "Responses subpath excluded", path: "/v1/responses/invalid", extra: `"image_ratio":1,"image_output":60`},
		{name: "missing writer marker", extra: `"image_output":60`},
		{name: "above input", extra: `"image_ratio":1,"image_output":201`},
		{name: "negative input", extra: `"image_ratio":1,"image_output":-60`},
		{name: "current marker takes precedence", extra: `"image_ratio":1,"image_output":60`, current: true, want: common.GetPointer(int64(80))},
		{name: "direct output is separate", extra: `"image_ratio":1,"image_output":60,"image_token_usage":{"image_output":9}`},
		{name: "current metering conflicts with direct input", extra: `"image_token_usage":{"image_input":60}`, current: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := tt.path
			if path == "" {
				path = "/v1/chat/completions"
			}
			admin := `"usage_billing_path":"billing-usage-gemini"`
			if tt.current {
				admin += `,"image_billing_input_tokens":80`
			}
			raw := `{"request_path":"` + path + `","usage_semantic":"gemini","billing_unit":"token","image":true,"admin_info":{` + admin + "}," + tt.extra + "}"
			fact := billingReconciliationLog{Type: LogTypeConsume, PromptTokens: 200, CompletionTokens: 20, Other: raw}
			row := usageLogRow{fact: fact, parsed: parseBillingReconciliationLog(fact)}
			require.NoError(t, common.UnmarshalJsonStr(raw, &row.other))
			metrics, wrongOutput := usageImageTokenDetails(row)
			assert.Equal(t, tt.wrongOutput, wrongOutput)
			if tt.want == nil {
				assert.NotContains(t, metrics, "image_input")
			} else {
				assert.Equal(t, *tt.want, metrics["image_input"])
			}
			if tt.name == "direct output is separate" {
				assert.EqualValues(t, 9, metrics["image_output"])
			} else {
				assert.NotContains(t, metrics, "image_output")
			}
			var other map[string]any
			require.NoError(t, common.UnmarshalJsonStr(raw, &other))
			charge := CustomerExportRow{EventType: "consume", BillingMode: BillingReconciliationModeToken, RequestCount: 1, InputTokens: 200, CacheReadTokens: 24}
			charge.FreezeStatementInputTokens(other, 200)
			assert.Equal(t, tt.want, charge.StatementInputTokenBreakdown().InputImageTokens)
			assert.Nil(t, charge.StatementInputTokenBreakdown().InputTextTokens)
		})
	}
}
