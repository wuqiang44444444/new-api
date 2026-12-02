package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCustomerStatementHistoricalInputTokenEvidence(t *testing.T) {
	for _, tt := range []struct {
		name  string
		lines string
		image int64
	}{
		{name: "reconciled image edit", lines: `[{"label":"Text Input","unit":"token","quantity":182},{"label":"Image In","unit":"token","quantity":4422},{"label":"Image Cache","unit":"token","quantity":0}]`, image: 4422},
		{name: "pricing zero without measured zero", lines: `[{"label":"Text Input","unit":"token","quantity":4604},{"label":"Image In","unit":"token","quantity":0},{"label":"Image Cache","unit":"token","quantity":0}]`},
		{name: "unclassified remainder", lines: `[{"label":"Text Input","unit":"token","quantity":181},{"label":"Image In","unit":"token","quantity":4422},{"label":"Image Cache","unit":"token","quantity":0}]`},
		{name: "duplicate image evidence", lines: `[{"label":"Text Input","unit":"token","quantity":182},{"label":"Image In","unit":"token","quantity":4422},{"label":"Image In","unit":"token","quantity":1},{"label":"Image Cache","unit":"token","quantity":0}]`},
		{name: "unclassified positive cache", lines: `[{"label":"Text Input","unit":"token","quantity":182},{"label":"Image In","unit":"token","quantity":4422},{"label":"Image Cache","unit":"token","quantity":1}]`},
		{name: "generic priced input", lines: `[{"label":"Input","unit":"token","quantity":182},{"label":"Image In","unit":"token","quantity":4422},{"label":"Image Cache","unit":"token","quantity":0}]`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			row := CustomerExportRow{BillingMode: BillingReconciliationModeToken, EventType: "consume", RequestCount: 1,
				InputTokens: 4604, PricingRule: "expression", PriceConversionBasis: "recorded_usd_price", ExplanationStatus: "available", BillingLineItems: tt.lines}
			actual := row.StatementInputTokenBreakdown()
			if tt.image == 0 {
				assert.Nil(t, actual.InputTextTokens)
				assert.Nil(t, actual.InputImageTokens)
				return
			}
			assert.Nil(t, actual.InputTextTokens, "pricing remainder does not prove text usage")
			require.NotNil(t, actual.InputImageTokens)
			assert.Equal(t, tt.image, *actual.InputImageTokens)
		})
	}
}

func TestCustomerStatementVersionKeepsExplicitUnknownAndZero(t *testing.T) {
	var old CustomerExportRow
	require.NoError(t, common.UnmarshalJsonStr(`{"event_type":"consume","billing_mode":"token","request_count":1,"input_tokens":407}`, &old))
	assert.Nil(t, old.CustomerInputTokenBreakdown)

	old.FreezeStatementInputTokens(map[string]any{
		"image_token_usage": map[string]any{"image_input": float64(0)},
	}, 407)
	raw, err := common.Marshal(old)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"input_text_tokens":null`)
	assert.Contains(t, string(raw), `"input_image_tokens":0`)
	line := BillingStatementVersionLine{Facts: string(raw), InputTokens: 407}
	facts, err := line.CustomerFacts()
	require.NoError(t, err)
	require.NotNil(t, facts.CustomerInputTokenBreakdown)
	assert.Nil(t, facts.InputTextTokens)
	require.NotNil(t, facts.InputImageTokens)
	assert.Zero(t, *facts.InputImageTokens)
}

func TestCustomerStatementConflictingInputEvidenceStaysUnknown(t *testing.T) {
	row := CustomerExportRow{
		BillingMode: BillingReconciliationModeToken, EventType: "consume", RequestCount: 1, InputTokens: 1000,
		PricingRule: "expression", PriceConversionBasis: "recorded_usd_price", ExplanationStatus: "available",
		BillingLineItems: `[{"label":"Text Input","unit":"token","quantity":300},{"label":"Image In","unit":"token","quantity":700},{"label":"Image Cache","unit":"token","quantity":0}]`,
	}
	require.NotNil(t, row.StatementInputTokenBreakdown().InputImageTokens)
	row.FreezeStatementInputTokens(map[string]any{
		"admin_info": map[string]any{"image_token_usage": map[string]any{}},
	}, 1000)
	assert.Equal(t, CustomerInputTokenBreakdown{}, row.StatementInputTokenBreakdown())
}

func TestCustomerStatementDirectInputTokenBounds(t *testing.T) {
	for _, tt := range []struct {
		name         string
		text, image  any
		totalUnknown bool
		want         CustomerInputTokenBreakdown
	}{
		{name: "each quantity has a bound", text: 101.0, image: 2.0, want: CustomerInputTokenBreakdown{InputImageTokens: common.GetPointer(int64(2))}},
		{name: "combined quantities have a bound", text: 99.0, image: 2.0},
		{name: "malformed counts", text: -1.0, image: 2.5},
		{name: "zero survives", text: 100.0, image: 0.0, want: CustomerInputTokenBreakdown{InputTextTokens: common.GetPointer(int64(100)), InputImageTokens: common.GetPointer(int64(0))}},
		{name: "known counts without a known total", text: 101.0, image: 2.0, totalUnknown: true,
			want: CustomerInputTokenBreakdown{InputTextTokens: common.GetPointer(int64(101)), InputImageTokens: common.GetPointer(int64(2))}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			row := CustomerExportRow{BillingMode: BillingReconciliationModeToken, EventType: "consume", RequestCount: 1,
				InputTokens: 100, InputTokensUnavailable: tt.totalUnknown}
			row.FreezeStatementInputTokens(map[string]any{
				"image_token_usage": map[string]any{"text_input": tt.text, "image_input": tt.image},
			}, 100)
			assert.Equal(t, tt.want, row.StatementInputTokenBreakdown())
		})
	}
}

func TestCustomerStatementVerifiesOriginalImageBillingMeter(t *testing.T) {
	for _, tt := range []struct {
		name, path string
		image      int64
		change     func(other, meter map[string]any)
		verified   bool
		imageOnly  bool
	}{
		{name: "positive edit", path: "/v1/images/edits", image: 700, verified: true},
		{name: "generation with pricing zero only", path: "/v1/images/generations"},
		{name: "generation with omitted image counter", path: "/v1/images/generations", change: func(_, meter map[string]any) { delete(meter, "img") }},
		{name: "zero without generation context", path: "/v1/images/edits"},
		{name: "different text count", imageOnly: true, path: "/v1/images/edits", image: 700, change: func(_, meter map[string]any) { meter["p"] = float64(301) }},
		{name: "audio mixed into input", imageOnly: true, path: "/v1/images/edits", image: 700, change: func(_, meter map[string]any) { meter["ai"] = float64(2) }},
		{name: "cache mixed into input", path: "/v1/images/edits", image: 700, change: func(_, meter map[string]any) { meter["img_cr"] = float64(2) }},
		{name: "locally estimated", path: "/v1/images/generations", change: func(other, _ map[string]any) {
			other["admin_info"] = map[string]any{"usage_billing_path": "estimated"}
		}},
		{name: "contradictory image counter", path: "/v1/images/edits", image: 700, change: func(other, _ map[string]any) {
			other["image_output"] = float64(8)
		}},
		{name: "invalid input takes precedence over output and pricing", path: "/v1/images/edits", image: 700, change: func(other, _ map[string]any) {
			other["image_token_usage"] = map[string]any{"image_output": float64(20)}
			other["admin_info"].(map[string]any)["image_token_usage"] = map[string]any{}
		}},
		{name: "old meter keeps proven image only", path: "/v1/images/edits", image: 700, imageOnly: true, change: func(_, meter map[string]any) {
			delete(meter, "cc12h")
		}},
		{name: "old meter with reported zero cache writes proves text", path: "/v1/images/edits", image: 700, verified: true, change: func(other, meter map[string]any) {
			delete(meter, "cc12h")
			other["cache_write_tokens_reported"], other["cache_write_tokens"] = true, float64(0)
		}},
		{name: "old meter with independently reported cache writes cannot prove text", path: "/v1/images/edits", image: 700, imageOnly: true, change: func(other, meter map[string]any) {
			delete(meter, "cc12h")
			other["cache_write_tokens_reported"], other["cache_write_tokens"] = true, float64(5)
		}},
		{name: "output is independent from input", path: "/v1/images/edits", image: 700, verified: true, change: func(other, _ map[string]any) {
			other["image_token_usage"] = map[string]any{"image_output": float64(20)}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			const total = 1000
			inputText := int64(total) - tt.image
			lines, err := common.Marshal([]map[string]any{
				{"label": "Text Input", "unit": "token", "quantity": inputText},
				{"label": "Image In", "unit": "token", "quantity": tt.image},
				{"label": "Image Cache", "unit": "token", "quantity": 0},
			})
			require.NoError(t, err)
			row := CustomerExportRow{
				EventType: "consume", BillingMode: BillingReconciliationModeToken, RequestCount: 1,
				InputTokens: total, PricingRule: "expression", PriceConversionBasis: "recorded_usd_price",
				ExplanationStatus: "available", BillingLineItems: string(lines),
			}
			meter := map[string]any{"c": 40.0, "ao": 0.0, "img_o": 100.0, "p": float64(inputText), "img": float64(tt.image), "len": float64(total),
				"ai": float64(0), "cr": float64(0), "img_cr": float64(0), "cc": float64(0), "cc1h": float64(0), "cc12h": float64(0)}
			other := map[string]any{"request_path": tt.path, "usage_semantic": "openai", "billing_unit": "token",
				"cache_tokens": float64(0), "billing_tokens": meter, "admin_info": map[string]any{"usage_billing_path": "upstream"}}
			if tt.image > 0 {
				other["image"], other["image_output"] = true, float64(tt.image)
			}
			if tt.change != nil {
				tt.change(other, meter)
			}
			row.FreezeStatementInputTokens(other, total)
			if !tt.verified {
				require.NotNil(t, row.CustomerInputTokenBreakdown)
				var want CustomerInputTokenBreakdown
				if tt.imageOnly {
					want.InputImageTokens = &tt.image
				}
				assert.Equal(t, want, row.StatementInputTokenBreakdown())
				return
			}
			assert.Equal(t, CustomerInputTokenBreakdown{
				InputTextTokens: &inputText, InputImageTokens: &tt.image,
			}, row.StatementInputTokenBreakdown())
		})
	}
}
