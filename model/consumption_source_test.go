package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConsumptionStoredMeters(t *testing.T) {
	l, _ := consumptionTestLog(t, 1798646400, 1, 81)
	l.Other = `{"billing_mode":"tiered_expr","model_price":3,"billing_unit":"token","billing_tokens":{"p":12000,"cr":5,"cc":11000,"cc1h":0,"cc12h":1.6,"ai_cr":3,"ao":"invalid"},"cache_creation_tokens_12h":4000,"admin_info":{"usage_billing_path":"upstream","statement_snapshot":{"contract_discount":null,"billing_mode":"stored"},"image_token_usage":{"image_input":7,"image_output":8}}}`
	f, err := (consumptionLogRow{Log: l}).fact(3, nil)
	require.NoError(t, err)
	require.NotNil(t, f)
	assert.Equal(t, "stored", f.Mode)
	assert.Equal(t, "token", f.Unit)
	assert.Nil(t, f.Line.ContractRatio)
	assert.Equal(t, "12000", f.Line.Customer.Input.String())
	assert.Equal(t, "5", f.Line.Customer.Read.String())
	assert.Equal(t, "11000", f.Line.Customer.Write.String())
	assert.Equal(t, "1.6", f.Line.Customer.Write12h.String())
	assert.Equal(t, "0", f.Line.Customer.Write1h.String())
	assert.Equal(t, "3", f.Line.Customer.AudioRead.String())
	assert.Nil(t, f.Line.Customer.AudioOutput)
	assert.Nil(t, f.Line.Upstream.Write)
	assert.Nil(t, f.Line.Upstream.Write30m)
	assert.Equal(t, common.GetPointer(int64(4000)), f.Line.Upstream.Write12h)
	assert.Equal(t, common.GetPointer(int64(7)), f.Line.Upstream.ImageInput)
	for _, raw := range []string{`{"billing_tokens":"invalid"}`, `{"billing_mode":"tiered_expr","model_price":1,"expr_b64":"!","billing_unit":"request","image_count":1}`} {
		l.Other = raw
		f, err := (consumptionLogRow{Log: l}).fact(3, nil)
		require.NoError(t, err)
		require.NotNil(t, f)
		assert.Equal(t, testQuota(81), f.Line.FinalQuota)
		assert.Empty(t, f.Mode)
		assert.Empty(t, f.Unit)
		assert.Nil(t, f.Line.Customer.Input)
		assert.Nil(t, f.Line.ChargedImages)
	}
}

func TestConsumptionTaskSettlement(t *testing.T) {
	task := consumptionTask{Task: Task{ID: 1, UserId: 7, AppID: 3, ChannelId: 2, Status: TaskStatusSuccess, FinishTime: 1798646400, Quota: 500, BillingState: TaskBillingStateDebt}}
	f, err := consumptionFromTask(&task, nil)
	require.NoError(t, err)
	assert.Nil(t, f.Line.FinalQuota)
	assert.NotZero(t, f.Line.Waiting)
	task.BillingState = TaskBillingStateSettled
	task.VideoRefundState = "refunded"
	task.VideoRefundQuota = 1000
	f, err = consumptionFromTask(&task, nil)
	require.NoError(t, err)
	assert.Equal(t, testQuota(1000), f.Line.FinalQuota)
	assert.Zero(t, f.Line.Waiting)
	assert.Empty(t, f.Mode)
	assert.Empty(t, f.Unit)
}

func TestConsumptionTaskReportedTokens(t *testing.T) {
	task := consumptionTask{Task: Task{ID: 1, UserId: 7, AppID: 3, Status: TaskStatusSuccess, FinishTime: 1798646400, Quota: 80, BillingState: TaskBillingStateSettled}}
	task.PrivateData.AsyncBilling = &TaskAsyncBillingContext{ActualUsageReported: true, ActualTokens: 123, CalculationSource: "settlement"}
	for _, unit := range []billingexpr.BillingUnit{"", billingexpr.BillingUnitRequest, billingexpr.BillingUnitToken} {
		task.settlement.unit = string(unit)
		f, err := consumptionFromTask(&task, nil)
		require.NoError(t, err)
		require.NotNil(t, f)
		assert.Equal(t, common.GetPointer(int64(123)), f.Line.Upstream.TaskTokens)
		if unit == billingexpr.BillingUnitToken {
			assert.Equal(t, common.GetPointer(int64(123)), f.Line.Customer.TaskTokens)
		} else {
			assert.Nil(t, f.Line.Customer.TaskTokens)
		}
	}
}

func TestConsumptionExpressionAndReportedZero(t *testing.T) {
	l, _ := consumptionTestLog(t, 1798646400, 1, 0)
	l.Other = `{"expr_b64":"IHAg","billing_mode":"tiered_expr","cache_tokens":0,"cache_read_tokens_reported":true,"cache_write_tokens":0,"cache_write_tokens_reported":false,"billing_tokens":{"cc":0},"admin_info":{"usage_billing_path":"upstream","statement_snapshot":{"expr_b64":"ignored"}}}`
	f, err := (consumptionLogRow{Log: l}).fact(3, nil)
	require.NoError(t, err)
	require.NotNil(t, f)
	assert.Equal(t, " p ", f.Expression)
	assert.Empty(t, f.Mode)
	assert.Nil(t, f.Line.Customer.Read)
	assert.Equal(t, "0", f.Line.Customer.Write.String())
	assert.Nil(t, f.Line.Upstream.Write)
	assert.Equal(t, common.GetPointer(int64(0)), f.Line.Upstream.Read)
	assert.Equal(t, testQuota(0), f.Line.FinalQuota)
	l.Other = `{"admin_info":{"usage_billing_path":"upstream"},"usage_semantic":"anthropic","cache_tokens":0,"cache_creation_tokens":10,"cache_creation_tokens_5m":7,"billing_tokens":{"cc":13}}`
	f, err = (consumptionLogRow{Log: l}).fact(3, nil)
	require.NoError(t, err)
	assert.Nil(t, f.Line.Upstream.Read)
	assert.Nil(t, f.Line.Upstream.Write)
	assert.Equal(t, common.GetPointer(int64(7)), f.Line.Upstream.Write5m)
	assert.Equal(t, "13", f.Line.Customer.Write.String())
	l.Other = `{"image_count":2,"billing_unit":"request"}`
	f, err = (consumptionLogRow{Log: l}).fact(3, nil)
	require.NoError(t, err)
	assert.Equal(t, common.GetPointer(int64(2)), f.Line.ChargedImages)
	assert.Nil(t, f.Line.Customer.Images)
	l.RequestId = "task-billing:3:create"
	f, err = (consumptionLogRow{Log: l}).fact(3, nil)
	require.NoError(t, err)
	assert.Nil(t, f)
}

func TestConsumptionReceiptWithoutCompletionDay(t *testing.T) {
	l, _ := consumptionTestLog(t, 1798646400, 1, 0)
	l.IsStream = true
	l.Other = `{"stream_status":{"end_reason":"client_gone"}}`
	f, err := (consumptionLogRow{Log: l}).fact(3, &UpstreamUsageReceipt{RecordedAt: l.CreatedAt + 3600})
	require.ErrorIs(t, err, errConsumptionEvidence)
	assert.Nil(t, f)
}

func TestConsumptionChannelTestUsesOnlyReportedMeters(t *testing.T) {
	l, _ := consumptionTestLog(t, 1798646400, 1, 300)
	l.TokenId, l.TokenName, l.Content = 0, nativeChannelTestMarker, nativeChannelTestMarker
	for _, path := range []string{"upstream", "local", "billing-usage-openai-estimated"} {
		l.Other = `{"admin_info":{"usage_billing_path":"` + path + `"}}`
		fact, err := (consumptionLogRow{Log: l}).fact(0, nil)
		require.NoError(t, err)
		require.NotNil(t, fact)
		assert.Nil(t, fact.Line.FinalQuota)
		assert.Zero(t, fact.Line.Customer.Calls)
		assert.EqualValues(t, 1, fact.Line.Upstream.Calls)
		if path == "upstream" {
			assert.Equal(t, common.GetPointer(int64(l.PromptTokens)), fact.Line.Upstream.Input)
			assert.Equal(t, common.GetPointer(int64(l.CompletionTokens)), fact.Line.Upstream.Output)
		} else {
			assert.Nil(t, fact.Line.Upstream.Input)
			assert.Nil(t, fact.Line.Upstream.Output)
		}
	}
}

func TestConsumptionMappedChannelTestShowsBothRecordedModels(t *testing.T) {
	ctx, db, reader, worker, day := consumptionReaderFixture(t, "parallel")
	require.NoError(t, db.Create(&Channel{Id: 2, ModelMapping: common.GetPointer(`{"model":"current-upstream"}`)}).Error)
	log, _ := consumptionTestLog(t, day.day, 1, 300)
	log.TokenId, log.TokenName, log.Content = 0, nativeChannelTestMarker, nativeChannelTestMarker
	log.Other = `{"usage_semantic":"anthropic","is_model_mapped":true,"upstream_model_name":"historical-upstream","admin_info":{"usage_billing_path":"upstream"}}`
	fact, err := (consumptionLogRow{Log: log}).fact(0, nil)
	require.NoError(t, err)
	require.NotNil(t, fact)
	publishConsumptionDay(t, ctx, worker, day, *fact)
	filter := ConsumptionFilter{View: "upstream", Start: day.day, End: day.day + 86400, Group: "detail", ChannelID: 2}
	selection, err := reader.Select(ctx, 9, filter, filter.End+dailyReportCloseDelay)
	require.NoError(t, err)
	page, _, err := reader.Read(ctx, 9, selection, ConsumptionCursor{}, 25, &ConsumptionNames{})
	require.NoError(t, err)
	require.Len(t, page.Rows, 1)
	row := page.Rows[0]
	require.NotNil(t, row.Upstream)
	assert.Equal(t, "model", row.Model)
	assert.Equal(t, "historical-upstream", row.Upstream.Provider)
	assert.True(t, row.Upstream.Test)
	assert.Nil(t, row.Charge)
}

func TestConsumptionRequestUnitWithLegacyTokenSnapshot(t *testing.T) {
	ctx, _, r, w, s := consumptionReaderFixture(t, "parallel")
	image, _ := consumptionTestLog(t, s.day, 1, 6006)
	image.ChannelId = 0
	image.PromptTokens, image.CompletionTokens = 2097, 14400
	image.Other = `{"billing_mode":"tiered_expr","billing_unit":"request","image_count":2,"fixed_price":0.015015015015015015,"cache_tokens":0,"admin_info":{"usage_billing_path":"upstream","statement_snapshot":{"billing_mode":"token"}}}`
	f, err := (consumptionLogRow{Log: image}).fact(3, nil)
	require.NoError(t, err)
	require.NotNil(t, f)
	assert.Equal(t, "token", f.Mode)
	assert.Empty(t, f.Unit)
	assert.Nil(t, f.Line.ChargedImages)
	assert.Nil(t, f.Line.Customer.Images)
	assert.Nil(t, f.Line.Usage.PromptTokens)
	assert.Nil(t, f.Line.Usage.CompletionTokens)
	assert.Nil(t, f.Line.Usage.CacheReadTokens)
	assert.Equal(t, common.GetPointer(int64(14400)), f.Line.Upstream.Output)

	// A token-only snapshot without a recorded unit still contributes its own usage.
	text, _ := consumptionTestLog(t, s.day, 2, 80)
	text.ChannelId = 0
	text.PromptTokens, text.CompletionTokens = 8, 2
	text.Other = `{"billing_mode":"tiered_expr","admin_info":{"statement_snapshot":{"billing_mode":"token"}}}`
	g, err := (consumptionLogRow{Log: text}).fact(3, nil)
	require.NoError(t, err)
	require.NotNil(t, g)
	publishConsumptionDay(t, ctx, w, s, *f, *g)
	filter := ConsumptionFilter{View: "self", Start: s.day, End: s.day + 86400, Group: "total"}
	sel, err := r.Select(ctx, 7, filter, s.day+100000)
	require.NoError(t, err)
	page, _, err := r.Read(ctx, 7, sel, ConsumptionCursor{}, 5, &ConsumptionNames{})
	require.NoError(t, err)
	require.Len(t, page.Rows, 1)
	row := page.Rows[0]
	assert.EqualValues(t, 2, row.Usage.Calls)
	assert.Empty(t, row.Charge.Amounts)
	assert.EqualValues(t, 1, row.Usage.MissingUsage)
	assert.Nil(t, row.Charge.ChargedImages)
	assert.Equal(t, "8", row.Usage.Values["prompt_tokens"].String())
	assert.Equal(t, "2", row.Usage.Values["completion_tokens"].String())
	assert.NotContains(t, row.Usage.Values, "cache_read_tokens")
}

func TestConsumptionImageCountAcrossDays(t *testing.T) {
	ctx, _, r, w, s := consumptionReaderFixture(t, "sqlite")
	start := s.day
	for i, other := range []string{
		`{"billing_mode":"tiered_expr","billing_unit":"request","image_count":2,"request_rules":["stored"]}`,
		`{"billing_mode":"tiered_expr","billing_unit":"request","image_count":1,"completed_image_count":2,"admin_info":{"statement_snapshot":{"billing_tokens":{"p":12}}}}`,
	} {
		l, _ := consumptionTestLog(t, s.day, i+1, 80)
		l.ChannelId = 0
		l.Other = other
		f, err := (consumptionLogRow{Log: l}).fact(3, nil)
		require.NoError(t, err)
		require.NotNil(t, f)
		assert.Equal(t, "request", f.Unit)
		assert.Nil(t, f.Line.Customer.Input)
		publishConsumptionDay(t, ctx, w, s, *f)
		s.day += 86400
	}
	f := ConsumptionFilter{View: "self", Start: start, End: s.day, Group: "total"}
	sel, err := r.Select(ctx, 7, f, s.day+dailyReportCloseDelay)
	require.NoError(t, err)
	page, _, err := r.Read(ctx, 7, sel, ConsumptionCursor{}, 5, &ConsumptionNames{})
	require.NoError(t, err)
	require.Len(t, page.Rows, 1)
	row := page.Rows[0]
	assert.Empty(t, row.Charge.Amounts)
	assert.Equal(t, common.GetPointer(int64(1)), row.Charge.ChargedImages)
	assert.Equal(t, "2", string(row.Usage.Values["images"]))
	assert.EqualValues(t, 1, row.Usage.MissingUsage)
}

func TestConsumptionImageDeliveryAndReportedUsage(t *testing.T) {
	task := consumptionTask{Task: Task{ID: 1, UserId: 7, AppID: 3, Status: TaskStatusSuccess, FinishTime: 1798646400, BillingState: TaskBillingStateSettled}}
	task.PrivateData.BillingContext = &TaskBillingContext{}
	task.settlement = consumptionSettlement{unit: "token", images: common.GetPointer(int64(3))}
	img := &TaskImageExecutionData{GenerationComplete: true, ResultManifest: make([]TaskImageArtifact, 4), ImageCount: 2}
	task.PrivateData.ImageTask = img
	require.NoError(t, common.UnmarshalJsonStr(`{"prompt_tokens":105,"completion_tokens":9,"cache_write_tokens_reported":true,"prompt_tokens_details":{"cached_creation_tokens":400,"cached_tokens":5}}`, &img.Usage))
	f, err := consumptionFromTask(&task, nil)
	require.NoError(t, err)
	assert.Nil(t, f.Line.Customer.Input)
	assert.Nil(t, f.Line.Customer.Output)
	assert.Nil(t, f.Line.Customer.Read)
	assert.Equal(t, common.GetPointer(int64(105)), f.Line.Upstream.Input)
	assert.Equal(t, common.GetPointer(int64(400)), f.Line.Upstream.Write)
	assert.Equal(t, common.GetPointer(int64(2)), f.Line.Customer.Images)
	assert.Equal(t, common.GetPointer(int64(3)), f.Line.ChargedImages)
	assert.Nil(t, f.Line.GroupRatio)
	img.ImageCount = 0
	img.Usage.CacheWriteTokensReported = common.GetPointer(false)
	task.PrivateData.BillingContext.TieredSnapshot = &billingexpr.BillingSnapshot{GroupRatio: 0}
	f, err = consumptionFromTask(&task, nil)
	require.NoError(t, err)
	assert.Nil(t, f.Line.Customer.Images)
	assert.Nil(t, f.Line.Upstream.Write)
	assert.Equal(t, common.GetPointer(0.0), f.Line.GroupRatio)
}
