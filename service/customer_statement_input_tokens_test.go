package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/csv"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCustomerStatementLogKeepsOutputAndInputEvidenceSeparate(t *testing.T) {
	for _, tt := range []struct {
		name          string
		inputReported bool
		public        bool
	}{
		{name: "output-only legacy log", public: true},
		{name: "output-only expression log"},
		{name: "invalid input with valid output in legacy log", inputReported: true, public: true},
		{name: "invalid input with valid output in expression log", inputReported: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			other := model.NewLogOther()
			appendImageTokenUsageForLog(other, &dto.Usage{ImageTokenUsage: &dto.ImageTokenUsage{
				ImageOutput: common.GetPointer(20), InputDetailsReported: tt.inputReported,
			}}, tt.public)
			var logged struct {
				Public *dto.ImageTokenUsage `json:"image_token_usage"`
				Admin  struct {
					Input *dto.ImageTokenUsage `json:"image_token_usage"`
				} `json:"admin_info"`
			}
			raw, err := common.Marshal(other)
			require.NoError(t, err)
			require.NoError(t, common.Unmarshal(raw, &logged))
			if tt.public {
				require.NotNil(t, logged.Public)
				assert.Equal(t, common.GetPointer(20), logged.Public.ImageOutput)
			} else {
				assert.Nil(t, logged.Public)
			}
			require.NotNil(t, logged.Admin.Input)
			assert.Equal(t, common.GetPointer(20), logged.Admin.Input.ImageOutput)
			assert.Equal(t, tt.inputReported, logged.Admin.Input.InvalidTextInput)
			assert.Equal(t, tt.inputReported, logged.Admin.Input.InvalidImageInput)
		})
	}
}

func TestCustomerStatementInputTokensMatchPageAndExportAcrossParts(t *testing.T) {
	db := setupVersionServiceTestDB(t)
	store := setupCustomerExportServiceTest(t)
	require.NoError(t, db.AutoMigrate(&model.SystemTask{}, &model.SystemTaskLock{}, &model.TaskBillingDelivery{}))

	previousQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = previousQuotaPerUnit })
	now := time.Now().In(billingExportTimezone())
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	day := today.AddDate(0, 0, -120)
	start := day.Unix()
	want := map[string][3]string{
		"edit":                    {"4604", "182", "4422"},
		"pricing-zero":            {"407", "", ""},
		"explicit-zero":           {"407", "407", "0"},
		"partial":                 {"1000", "", "700"},
		"conflict":                {"4604", "", ""},
		"legacy-no-cache-proof":   {"1000", "", "700"},
		"legacy-zero-cache-write": {"1000", "300", "700"},
		"legacy-gemini-responses": {"200", "", "60"},
		"current-gemini-native":   {"200", "120", "80"},
	}
	var conflicting map[string]any
	require.NoError(t, common.UnmarshalJsonStr(imageBillingMeterFixture(t, "/v1/images/edits", 182, 4422), &conflicting))
	conflicting["image_output"] = 1
	conflictingLog, err := common.Marshal(conflicting)
	require.NoError(t, err)
	logs := []model.Log{
		{UserId: 42, CreatedAt: start + 1, RequestId: "edit", Type: model.LogTypeConsume, Quota: 9026, PromptTokens: 4604,
			Other: imageBillingMeterFixture(t, "/v1/images/edits", 182, 4422)},
		{UserId: 42, CreatedAt: start + 2, RequestId: "pricing-zero", Type: model.LogTypeConsume, Quota: 407, PromptTokens: 407,
			Other: imageBillingMeterFixture(t, "/v1/images/generations", 407, 0)},
		{UserId: 42, CreatedAt: start + 3, RequestId: "partial", Type: model.LogTypeConsume, Quota: 30, PromptTokens: 1000,
			Other: `{"input_tokens_total":1000,"image_token_usage":{"image_input":700}}`},
		{UserId: 42, CreatedAt: start + 4, RequestId: "explicit-zero", Type: model.LogTypeConsume, Quota: 407, PromptTokens: 407,
			Other: `{"input_tokens_total":407,"image_token_usage":{"text_input":407,"image_input":0}}`},
		{UserId: 42, CreatedAt: start + 5, RequestId: "conflict", Type: model.LogTypeConsume, Quota: 9026, PromptTokens: 4604,
			Other: string(conflictingLog)},
	}
	for i, id := range []string{"legacy-no-cache-proof", "legacy-zero-cache-write"} {
		var facts map[string]any
		require.NoError(t, common.UnmarshalJsonStr(imageBillingMeterFixture(t, "/v1/images/edits", 300, 700), &facts))
		meter := facts["billing_tokens"].(map[string]any)
		delete(meter, "cc12h")
		meter["ao"], meter["img_o"] = 0, 50
		facts["expr_b64"] = base64.StdEncoding.EncodeToString([]byte(`tier("base", p * 2 + img * 4 + img_cr * 1 + c * 2 + img_o * 2)`))
		if i == 1 {
			facts["cache_write_tokens_reported"], facts["cache_write_tokens"] = true, 0
			facts["completed_image_count"] = 1
		}
		raw, err := common.Marshal(facts)
		require.NoError(t, err)
		logs = append(logs, model.Log{UserId: 42, CreatedAt: start + 6 + int64(i), RequestId: id,
			ModelName: "legacy-image", Type: model.LogTypeConsume, Quota: 1750, PromptTokens: 1000, CompletionTokens: 50, Other: string(raw)})
	}
	currentGemini := model.NewLogOther()
	canonicalMetadata := &dto.GeminiUsageMetadata{PromptTokenCount: 200, PromptTokensDetails: []dto.GeminiPromptTokensDetails{
		{Modality: "TEXT", TokenCount: 120}, {Modality: "IMAGE", TokenCount: 80},
	}}
	const nativePath = "/v1beta/models/deployment:streamGenerateContent"
	for key, value := range map[string]any{
		"request_path": nativePath, "usage_semantic": "gemini", "billing_unit": "token",
		"cache_tokens": 24, "image": true, "image_ratio": 1,
	} {
		currentGemini.SetPublic(key, value)
	}
	currentGemini.SetAdmin("usage_billing_path", "billing-usage-gemini")
	currentGemini.SetAdmin("image_billing_input_tokens", 80)
	appendGeminiTextInputEvidence(currentGemini, &dto.Usage{BillingUsage: dto.NewGeminiChatBillingUsage(canonicalMetadata)}, nativePath)
	logs = append(logs,
		model.Log{UserId: 42, CreatedAt: start + 8, RequestId: "legacy-gemini-responses", ModelName: "legacy-gemini-responses",
			Type: model.LogTypeConsume, Quota: 300, PromptTokens: 200, CompletionTokens: 20,
			Other: `{"request_path":"/v1/responses","usage_semantic":"gemini","billing_unit":"token","cache_tokens":24,"image":true,"image_ratio":1,"image_output":60,"admin_info":{"usage_billing_path":"billing-usage-gemini"}}`},
		model.Log{UserId: 42, CreatedAt: start + 9, RequestId: "current-gemini-native", ModelName: "current-gemini-native",
			Type: model.LogTypeConsume, Quota: 200, PromptTokens: 200, CompletionTokens: 20, Other: currentGemini.JSONString()},
	)
	require.NoError(t, db.Create(&logs).Error)
	prepareDailyReportExportTest(t)
	const taskID, runner = "export-fixture", "runner"
	require.NoError(t, model.BuildBillingReportDay(t.Context(), start, taskID, runner, nil,
		func(log *model.Log, row *model.CustomerExportRow) {
			attachCustomerExportBillingExplanation(log, row, common.QuotaPerUnit)
			row.CustomerInputTokenBreakdown = nil // A previously published generation.
		}))
	oldBound, oldReport, err := model.ResolveBillingReport(t.Context(), start, start+86399, "")
	require.NoError(t, err)
	period, err := model.ResolveUsageAnalyticsPeriod("day", day.Format(time.DateOnly), now.Unix())
	require.NoError(t, err)
	require.NoError(t, model.BuildUsageReportDay(t.Context(), period.Date, taskID, runner, nil))
	oldUsage, err := model.FreezeUsageReportReferences(t.Context(), period, nil)
	require.NoError(t, err)
	require.Len(t, oldUsage, 1)
	yesterday := today.AddDate(0, 0, -1)
	require.NoError(t, model.BuildBillingReportDay(t.Context(), yesterday.Unix(), taskID, runner, nil, nil))
	require.NoError(t, model.BuildUsageReportDay(t.Context(), yesterday.Format(time.DateOnly), taskID, runner, nil))
	require.NoError(t, db.Table("billing_report_generations").Where("id = ?", oldReport.Version).Update("detail_projection_version", 0).Error)
	require.NoError(t, db.Table("usage_report_days").Where("start = ?", start).Update("meter_version", 11).Error)
	rawHead := fmt.Sprintf(`{"Start":%d,"Generation":%q,"MeterVersion":11}`, start, oldUsage[0].Generation)
	require.NoError(t, db.Table("usage_report_day_rows").Where("generation = ? AND user_id = -1", oldUsage[0].Generation).Update("payload", rawHead).Error)
	require.NoError(t, db.Table("daily_report_retries").Create(map[string]any{
		"start": start, "kind": model.DailyReportUsage, "release_version": 13,
		"coverage_issue": true, "failure_reason": "coverage", "retry_at": now.Add(24 * time.Hour).Unix(),
	}).Error)
	require.NoError(t, db.Table("billing_report_source_cursors").Create(map[string]any{
		"id": 2, "original_replay_version": model.CustomerOriginalReplayVersion, "replay_before": 0,
	}).Error)
	_, pending, err := model.ResolveBillingReport(t.Context(), start, start+86399, "")
	require.NoError(t, err)
	require.Equal(t, []string{period.Date}, pending.RebuildingDays)
	for range 2 {
		require.NoError(t, runDailyReport(t.Context(), &model.SystemTask{TaskID: taskID}, runner, func(ctx context.Context) error { return ctx.Err() }))
	}
	bound, report, err := model.ResolveBillingReport(t.Context(), start, start+86399, "")
	require.NoError(t, err)
	require.NotEqual(t, oldReport.Version, report.Version)
	filter := model.BillingStatementLogFilter{UserId: 42, Start: start, End: start + 86399}
	oldPage, err := model.GetBillingStatementLogs(oldBound, filter, 1, 10, common.RoleCommonUser)
	require.NoError(t, err)
	for _, log := range oldPage.Items {
		assert.Contains(t, log.Other, `"input_text_tokens":null`)
	}
	page, err := model.GetBillingStatementLogs(bound, filter, 1, 10, common.RoleCommonUser)
	require.NoError(t, err)
	require.Len(t, page.Items, len(want))
	AttachLogsBillingDisplay(page.Items)
	pageValues := make(map[string][3]string, len(page.Items))
	pagePrices := make(map[string][]model.BillingUnitPrice, len(page.Items))
	for _, log := range page.Items {
		var other struct {
			Facts struct {
				model.CustomerExportRow
				Applicable bool `json:"input_token_usage"`
			} `json:"billing_facts"`
			Prices []model.BillingUnitPrice `json:"billing_unit_prices"`
		}
		require.NoError(t, common.UnmarshalJsonStr(log.Other, &other))
		require.True(t, other.Facts.Applicable)
		assert.NotContains(t, log.Other, `"image_token_usage"`)
		assert.NotContains(t, log.Other, `"priced_input_tokens"`)
		require.NotNil(t, other.Facts.CustomerInputTokenBreakdown)
		total := other.Facts.InputTokens
		pageValues[log.RequestId] = [3]string{csvOptionalCount(&total), csvOptionalCount(other.Facts.InputTextTokens), csvOptionalCount(other.Facts.InputImageTokens)}
		pagePrices[log.RequestId] = other.Prices
	}
	assert.Equal(t, want, pageValues)
	assert.Contains(t, pagePrices["edit"], model.BillingUnitPrice{Label: "Image In", Unit: "token", Price: 4, Basis: 1000000})
	assert.Empty(t, pagePrices["partial"])
	assert.EqualValues(t, 22896, page.Quota)
	assert.Equal(t, oldPage.Quota, page.Quota)

	request := CustomerExportRequest{JobType: model.CustomerExportJobTypeStatementDetails, StartTimestamp: start, EndTimestamp: start + 86400, ReportVersion: report.Version}
	staleRequest := request
	staleRequest.ReportVersion = oldReport.Version
	_, err = SubmitCustomerExportJob(42, 42, staleRequest)
	require.ErrorIs(t, err, ErrCustomerExportInvalidRequest)
	job, err := SubmitCustomerExportJob(42, 42, request)
	require.NoError(t, err)
	filters, err := job.DecodeFilters()
	require.NoError(t, err)
	assert.Equal(t, customerStatementDetailFieldVersion, filters.FieldVersion)
	claimed, err := model.ClaimNextQueuedCustomerExportJob("statement-input", common.GetTimestamp()+120, 1800)
	require.NoError(t, err)
	require.NotNil(t, claimed)
	runCustomerExportJob(t.Context(), claimed, claimed.Executor, &customerExportPressureTracker{
		statementPolicy: customerStatementExportPolicy{partRows: 2, beforeBatch: func(context.Context) error { return nil }},
	})
	finished, err := model.GetCustomerExportJob(job.JobID)
	require.NoError(t, err)
	require.Equal(t, model.CustomerExportJobStatusSucceeded, finished.Status, finished.ErrorCode)
	artifact := finished.DecodeArtifact()
	require.NotNil(t, artifact)
	require.Len(t, artifact.Files, 5)
	assert.EqualValues(t, 22896, artifact.StatementTotals.Net)

	csvValues := make(map[string][3]string)
	for _, file := range artifact.Files {
		rows, readErr := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(store.uploaded[file.ObjectKey], []byte(customerExportCsvBOM)))).ReadAll()
		require.NoError(t, readErr)
		require.Subset(t, rows[0], []string{"输入 Token", "文本输入 Token", "图片输入 Token", "单价"})
		for _, row := range rows[1:] {
			cells := reconciliationTestCells(t, customerStatementDetailColumnsWithUnitPrice, row)
			csvValues[cells["request_id"]] = [3]string{cells["input_tokens"], cells["input_text_tokens"], cells["input_image_tokens"]}
			assert.Equal(t, csvBillingUnitPrices("zh", pagePrices[cells["request_id"]]), cells["unit_price"])
			if cells["input_text_tokens"] == "" || cells["input_image_tokens"] == "" {
				assert.Contains(t, cells["notes"], "总量已记录，分项无法核验")
			} else {
				assert.NotContains(t, cells["notes"], "分项无法核验")
			}
		}
	}
	usage, usageReport, err := model.GetPublishedUsageCustomerByBillingMode(t.Context(), period, 42, "legacy-image")
	require.NoError(t, err)
	require.Len(t, usageReport.References, 1)
	assert.NotEqual(t, oldUsage[0], usageReport.References[0])
	_, err = model.FreezeUsageReportReferences(t.Context(), period, oldUsage)
	require.NoError(t, err, "existing v11 exports still have a valid immutable source")
	_, err = model.FreezeUsageReportExport(t.Context(), period, oldUsage)
	require.Error(t, err, "a new export must bind the current projection")
	require.NotNil(t, usage.Total.ActualImageCount)
	assert.EqualValues(t, 1, *usage.Total.ActualImageCount)
	assert.EqualValues(t, 1, usage.Total.ActualImageCountMissingRows)
	assert.EqualValues(t, 1400, usage.Total.TokenDetails["image_input"])
	assert.EqualValues(t, 100, usage.Total.TokenDetails["image_output"])
	assert.EqualValues(t, 3500, usage.Total.NetQuota)
	for modelName, imageTokens := range map[string]int64{"legacy-gemini-responses": 60, "current-gemini-native": 80} {
		chatUsage, _, err := model.GetPublishedUsageCustomerByBillingMode(t.Context(), period, 42, modelName)
		require.NoError(t, err)
		assert.Equal(t, imageTokens, chatUsage.Total.TokenDetails["image_input"])
		assert.NotContains(t, chatUsage.Total.TokenDetails, "image_output")
	}
	usageJob, err := SubmitUsageAnalyticsExport(42, UsageAnalyticsExportRequest{
		View: "self", Period: "day", Date: period.Date, ModelName: "legacy-image", ReportDays: usageReport.References,
	})
	require.NoError(t, err)
	usageFilters, err := usageJob.DecodeFilters()
	require.NoError(t, err)
	require.Equal(t, usageAnalyticsExportFieldVersion, usageFilters.FieldVersion)
	usageRows, _, err := usageAnalyticsExportRows(t.Context(), usageJob, "self", period, usageFilters, customerExportScopeColumns{Language: "zh"})
	require.NoError(t, err)
	require.Len(t, usageRows, 1)
	cells := usageTestCells(t, usageRows[0], "self", "")
	assert.Equal(t, "1", cells["actual_images"])
	assert.Equal(t, "1400", cells["image_input"])
	assert.Equal(t, "100", cells["image_output"])
	assert.Contains(t, cells["notes"], "1 笔缺少实际出图张数")
	var queued int64
	require.NoError(t, db.Table("billing_report_rebuilds").Where("start = ?", start).Count(&queued).Error)
	assert.Zero(t, queued)
	assert.Equal(t, pageValues, csvValues)
	reused, err := SubmitCustomerExportJob(42, 42, request)
	require.NoError(t, err)
	assert.Equal(t, finished.JobID, reused.JobID)
}

func imageBillingMeterFixture(t *testing.T, path string, inputText, inputImage int) string {
	t.Helper()
	expression := base64.StdEncoding.EncodeToString([]byte(`tier("base", p * 2 + img * 4 + img_cr * 1 + c * 2)`))
	facts := map[string]any{
		"request_path": path, "billing_mode": "tiered_expr", "billing_unit": "token", "usage_semantic": "openai",
		"matched_tier": "base", "expr_b64": expression, "group_ratio": 1, "contract_applicable": false, "cache_tokens": 0,
		"admin_info": map[string]any{"usage_billing_path": "upstream"},
		"billing_tokens": map[string]int{"p": inputText, "img": inputImage, "len": inputText + inputImage, "c": 0,
			"cr": 0, "img_cr": 0, "ai": 0, "cc": 0, "cc1h": 0, "cc12h": 0},
	}
	if inputImage > 0 {
		facts["image"], facts["image_output"] = true, inputImage
	}
	raw, err := common.Marshal(facts)
	require.NoError(t, err)
	return string(raw)
}

func TestBillingStatementVersionInputTokensMatchDetailCsv(t *testing.T) {
	db := setupVersionServiceTestDB(t)
	t.Setenv("TMPDIR", t.TempDir())
	v := &model.BillingStatementVersion{
		DraftPublicId: "bsv_input_tokens", QuotaPerUnit: 500000, Currency: "USD", CurrencyRate: 1,
		Status: model.BillingStatementVersionConfirmed, Integrity: `{"rows":3,"gross":427,"refund":0}`,
	}
	require.NoError(t, db.Create(v).Error)
	entries := []model.CustomerExportRow{
		{RequestId: "legacy", EventType: "consume", Quota: 10, BillingMode: model.BillingReconciliationModeToken,
			RequestCount: 1, InputTokens: 4604, PricingRule: "expression", PriceConversionBasis: "recorded_usd_price", ExplanationStatus: "available",
			BillingLineItems: `[{"label":"Text Input","unit":"token","quantity":182},{"label":"Image In","unit":"token","quantity":4422},{"label":"Image Cache","unit":"token","quantity":0}]`},
		{RequestId: "explicit-zero", EventType: "consume", Quota: 10, BillingMode: model.BillingReconciliationModeToken, RequestCount: 1, InputTokens: 407},
	}
	entries[1].FreezeStatementInputTokens(map[string]any{
		"image_token_usage": map[string]any{"text_input": float64(407), "image_input": float64(0)},
	}, 407)
	source := &model.Log{RequestId: "pricing-zero", Type: model.LogTypeConsume, Quota: 407, PromptTokens: 407,
		Other: imageBillingMeterFixture(t, "/v1/images/generations", 407, 0)}
	row := model.CustomerBillingLogRow(source)
	attachCustomerExportBillingExplanation(source, &row, v.QuotaPerUnit)
	entries = append(entries, row)
	expected := map[string][3]string{
		"legacy": {"4604", "", "4422"}, "explicit-zero": {"407", "407", "0"}, "pricing-zero": {"407", "", ""},
	}
	fromFrozenLines := make(map[string][3]string)
	for i, entry := range entries {
		raw, err := common.Marshal(entry)
		require.NoError(t, err)
		line := model.BillingStatementVersionLine{VersionId: v.ID, Sequence: int64(i), RequestId: entry.RequestId,
			LogType: model.LogTypeConsume, Quota: entry.Quota, InputTokens: entry.InputTokens, Facts: string(raw)}
		require.NoError(t, db.Create(&line).Error)
		facts, err := line.CustomerFacts()
		require.NoError(t, err)
		split := facts.StatementInputTokenBreakdown()
		fromFrozenLines[entry.RequestId] = [3]string{csvOptionalCount(&facts.InputTokens), csvOptionalCount(split.InputTextTokens), csvOptionalCount(split.InputImageTokens)}
	}
	assert.Equal(t, expected, fromFrozenLines)
	file, err := writeBillingStatementVersionDetailCsv(t.Context(), v, customerStatementDetailFieldVersion)
	require.NoError(t, err)
	require.NotNil(t, file)
	assert.Equal(t, customerStatementDetailFieldVersion, file.formatVersion)
	raw, err := os.ReadFile(file.path)
	require.NoError(t, err)
	rows, err := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(raw, []byte(customerExportCsvBOM)))).ReadAll()
	require.NoError(t, err)
	require.Len(t, rows, 4)
	require.Subset(t, rows[0], []string{"Input tokens", "Text input tokens", "Image input tokens", "Unit price"})
	csvValues := make(map[string][3]string)
	for _, row := range rows[1:] {
		cells := reconciliationTestCells(t, customerStatementDetailColumnsWithUnitPrice, row)
		csvValues[cells["request_id"]] = [3]string{cells["input_tokens"], cells["input_text_tokens"], cells["input_image_tokens"]}
		if cells["request_id"] == "legacy" {
			assert.Empty(t, cells["unit_price"], "legacy quantities do not prove a zero unit price")
		}
	}
	assert.Equal(t, fromFrozenLines, csvValues)
	legacyFile, err := writeBillingStatementVersionDetailCsv(t.Context(), v, customerStatementExportFieldVersion)
	require.NoError(t, err)
	raw, err = os.ReadFile(legacyFile.path)
	require.NoError(t, err)
	legacyRows, err := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(raw, []byte(customerExportCsvBOM)))).ReadAll()
	require.NoError(t, err)
	require.Len(t, legacyRows, 4)
	assert.NotContains(t, legacyRows[0], "Text input tokens")
	assert.NotContains(t, legacyRows[0], "Image input tokens")
	assert.NotContains(t, legacyRows[0], "Unit price")
}
