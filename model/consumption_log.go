package model

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Decode each optional column independently. One malformed value cannot
// suppress another column or the charge stored on the log itself.
func consumptionValue[T any](raw json.RawMessage) *T {
	var v *T
	if len(raw) == 0 || common.Unmarshal(raw, &v) != nil {
		return nil
	}
	return v
}

func (f *consumptionFact) readStatement(other map[string]json.RawMessage) bool {
	var admin, snapshot map[string]json.RawMessage
	_ = common.Unmarshal(other["admin_info"], &admin)
	_ = common.Unmarshal(admin["statement_snapshot"], &snapshot)
	l := &f.Line

	f.Mode = billingBreakdownString(snapshot["billing_mode"])
	f.Provider = billingBreakdownString(snapshot["provider_model"])
	l.GroupRatio = consumptionValue[float64](snapshot["group_ratio"])
	if v, ok := billingReconciliationFloat(snapshot["contract_discount"]); ok && string(snapshot["contract_discount"]) != "null" {
		l.ContractRatio = &v
	}
	if n := consumptionValue[int64](snapshot["contract_id"]); n != nil {
		l.ContractID = *n
	}
	if n := consumptionValue[int64](snapshot["contract_version"]); n != nil {
		l.ContractVersion = *n
	}
	if raw, ok := other["expr_b64"]; ok {
		f.ExpressionRecorded = true
		if encoded := consumptionValue[string](raw); encoded != nil {
			if data, err := base64.StdEncoding.DecodeString(*encoded); err == nil {
				f.Expression = string(data)
			}
		}
	}
	status := billingBreakdownString(other["billing_usage_status"])
	if status == "unverified" {
		return false
	}
	var tokens, selected map[string]json.RawMessage
	_ = common.Unmarshal(other["billing_tokens"], &tokens)
	_ = common.Unmarshal(snapshot["billing_tokens"], &selected)
	var rules []json.RawMessage
	_ = common.Unmarshal(other["request_rules"], &rules)
	count := consumptionValue[int64](other["image_count"])
	fixedImage := other["billing_mode"] == nil && count != nil
	recordedUnit := billingBreakdownString(other["billing_unit"])
	imageMeter := fixedImage || len(selected) > 0
	if imageMeter || len(rules) > 0 || len(tokens) > 0 || status == "confirmed" {
		f.Unit = recordedUnit
	}
	// The log can record an estimated unit. A non-token unit rules out the
	// snapshot's default token mode even when no final unit can be published.
	if recordedUnit != "" && recordedUnit != "token" {
		if recordedUnit == "request" && imageMeter {
			l.ChargedImages = count
		}
		return false
	}
	switch f.Mode {
	case BillingReconciliationModePerCall, BillingReconciliationModePerImage, BillingReconciliationModePerSecond, BillingReconciliationModeDurationAndCount:
		return false
	}
	// Only the outer settlement object contains billing components.
	for i, dest := range l.Customer.tokens() {
		key := [tokenMetricCount]string{"p", "c", "cr", "cc", "cc1h", "cc12h", "img", "img_cr", "img_o", "ai", "ai_cr", "ao"}[i]
		*dest = consumptionValue[billedTokens](tokens[key])
	}
	return f.Mode == BillingReconciliationModeToken || f.Unit == "token"
}

func (l *consumptionDetail) readLogUsage(row consumptionLogRow, other map[string]json.RawMessage) {
	m := &l.Usage
	if !row.PromptMissing {
		m.PromptTokens = common.GetPointer(int64(row.PromptTokens))
	}
	if !row.CompletionMissing {
		m.CompletionTokens = common.GetPointer(int64(row.CompletionTokens))
	}
	if string(other["ws"]) == "true" || string(other["audio"]) == "true" {
		m.AudioInputTokens = consumptionValue[int64](other["audio_input"])
		m.AudioOutputTokens = consumptionValue[int64](other["audio_output"])
	} else {
		m.AudioInputTokens = consumptionValue[int64](other["audio_input_token_count"])
		m.CacheReadTokens = consumptionValue[int64](other["cache_tokens"])
	}
	m.CacheWriteTokens = consumptionValue[int64](other["cache_write_tokens"])
	l.Customer.Write5m = consumptionValue[int64](other["cache_creation_tokens_5m"])
	m.CacheWrite1hTokens = consumptionValue[int64](other["cache_creation_tokens_1h"])
	m.CacheWrite12hTokens = consumptionValue[int64](other["cache_creation_tokens_12h"])
	var admin, split map[string]json.RawMessage
	_ = common.Unmarshal(other["admin_info"], &admin)
	_ = common.Unmarshal(admin["image_token_usage"], &split)
	m.ImageInputTokens = consumptionValue[int64](admin["image_billing_input_tokens"])
	m.ImageOutputTokens = consumptionValue[int64](split["image_output"])
}

func consumptionLogMeters(row consumptionLogRow, other map[string]json.RawMessage, channelTest bool) consumptionMeters {
	m := consumptionMeters{Calls: 1}
	if !row.CompletionMissing {
		m.Output = common.GetPointer(int64(row.CompletionTokens))
	}
	if !channelTest {
		m.Input = consumptionValue[int64](other["input_tokens_total"])
	} else if !row.PromptMissing {
		m.Input = common.GetPointer(int64(row.PromptTokens))
	}
	m.AudioInput = consumptionValue[int64](other["audio_input"])
	m.AudioOutput = consumptionValue[int64](other["audio_output"])
	m.Images = consumptionValue[int64](other["completed_image_count"])
	m.Reasoning = consumptionValue[int64](other["reasoning_tokens"])
	var admin, split map[string]json.RawMessage
	_ = common.Unmarshal(other["admin_info"], &admin)
	_ = common.Unmarshal(admin["image_token_usage"], &split)
	m.ImageInput = consumptionValue[int64](split["image_input"])
	m.ImageOutput = consumptionValue[int64](split["image_output"])
	logCache(&m, other, channelTest)
	return m
}

// AppID is the proven historical application. Never resolve it from today's
// token owner. A nil result means the evidence belongs to a different source.
func (row consumptionLogRow) fact(appID int, receipt *UpstreamUsageReceipt) (*consumptionFact, error) {
	log := row.Log
	other, err := consumptionLogEvidence(log)
	if err != nil || other == nil {
		return nil, err
	}
	test := isNativeChannelTestLog(log.Type, log.TokenId, log.TokenName, log.Content)
	delivered := usageConsumeResult(other) == usageResultSuccess
	var admin map[string]json.RawMessage
	_ = common.Unmarshal(other["admin_info"], &admin)
	if !delivered && (row.QuotaMissing || log.Quota == 0) {
		if receipt != nil {
			// RecordedAt is the receipt save time. No upstream completion day was recorded.
			return nil, errConsumptionEvidence
		}
		return nil, nil
	}
	f := &consumptionFact{Model: log.ModelName, Protocol: billingBreakdownString(other["usage_semantic"])}
	l := &f.Line
	l.FinishedAt, l.SourceID = log.CreatedAt, int64(log.Id)
	l.Group = consumptionGroup{UserID: log.UserId, AppID: appID, TokenID: log.TokenId, ChannelID: log.ChannelId, Test: test}
	var source upstreamCancellationLog
	_ = common.UnmarshalJsonStr(log.Other, &source)
	reported := false
	switch source.AdminInfo.UsageBillingPath {
	case "billing-usage-openai", "billing-usage-anthropic", "billing-usage-gemini", "upstream":
		reported = true
	}
	if test {
		f.Key = []any{"test", log.ChannelId, log.RequestId}
		f.Provider = billingBreakdownString(other["upstream_model_name"])
		l.Upstream.Calls = 1
		if reported {
			l.Upstream = consumptionLogMeters(row, other, test)
		}
		l.UpstreamFinishedAt = log.CreatedAt
		l.Group.UserID, l.Group.AppID = 0, 0
	} else {
		if appID <= 0 || log.UserId <= 0 {
			return nil, errConsumptionEvidence
		}
		f.CustomerName, f.TokenName = log.Username, log.TokenName
		f.Key = []any{"sync", log.UserId, appID, log.RequestId}
		if !row.QuotaMissing {
			l.FinalQuota = common.GetPointer(int64(log.Quota))
		}
		if billingBreakdownString(other["billing_source"]) == "subscription" {
			if consumed := consumptionValue[int64](other["subscription_consumed"]); consumed != nil && *consumed >= 0 {
				l.FinalQuota = consumed
			}
		}
		l.OriginalQuota = consumptionValue[int64](admin[StatementOriginalQuotaLogKey])
		if f.readStatement(other) {
			l.readLogUsage(row, other)
		}
		l.Customer.Calls = 1
		l.Customer.Images = consumptionValue[int64](other["completed_image_count"])
		l.Interrupted = log.IsStream && source.StreamStatus.EndReason == "client_gone"
		if delivered {
			l.Upstream.Calls = 1
		}
		if reported && (delivered || source.StreamStatus.ResponseStatus == "completed") {
			l.Upstream = consumptionLogMeters(row, other, test)
		}
	}
	if receipt != nil {
		meters := consumptionReceiptMeters(*receipt)
		fillMeters(&l.Upstream, &meters)
		l.ReceiptIncluded = true
	}
	return f, nil
}

func consumptionReceiptMeters(r UpstreamUsageReceipt) consumptionMeters {
	u := r.Usage
	return consumptionMeters{Calls: 1, Input: &u.InputTokens, Output: &u.OutputTokens, Read: &u.CacheReadTokens, Write: &u.CacheWriteTokens,
		Write5m: r.Cache5m, Write30m: r.Cache30m, Write1h: r.Cache1h, Write12h: r.Cache12h, ImageInput: r.ImageInput, ImageOutput: r.ImageOutput}
}

// Log maps nullable database counts to Go ints. Keep SQL NULL distinct from a recorded zero.
type consumptionLogRow struct {
	Log               `gorm:"embedded"`
	QuotaMissing      bool
	PromptMissing     bool
	CompletionMissing bool
}

const consumptionLogColumns = "*, quota IS NULL AS quota_missing, prompt_tokens IS NULL AS prompt_missing, completion_tokens IS NULL AS completion_missing"

// Read one bounded page from the canonical hot/archived log view. The caller
// owns the batch budget. An unavailable archive is never an empty page.
func readConsumptionLogPage(ctx context.Context, db *gorm.DB, start, end int64, after logPageCursor, limit int) ([]consumptionLogRow, error) {
	if start <= 0 || end <= start || limit <= 0 {
		return nil, errConsumptionEvidence
	}
	scope := archiveLogScope{filter: LogFilter{Type: LogTypeConsume}, after: after, limit: limit, preserveLogNulls: true}
	src, closeRead, err := archiveReadDB(context.WithValue(ctx, archiveLogScopeKey{}, scope), db, start, end-1, 0)
	if err != nil {
		return nil, err
	}
	defer closeRead()
	q := src.Where("created_at >= ? AND created_at < ? AND type = ?", start, end, LogTypeConsume)
	if after.Time > 0 {
		q = q.Where("created_at <= ? AND (created_at < ? OR id < ?)", after.Time, after.Time, after.ID)
	}
	var rows []consumptionLogRow
	err = q.Model(&Log{}).Select(consumptionLogColumns).Order("created_at DESC, id DESC").Limit(limit).Find(&rows).Error
	return rows, err
}

func separateConsumptionSource(log Log) bool {
	return log.Type != LogTypeConsume || strings.HasPrefix(log.RequestId, "task-billing:") || strings.HasPrefix(log.RequestId, "billing-log-repair:") || strings.HasPrefix(log.RequestId, "ark-session:") || strings.HasPrefix(log.RequestId, "ark-storage:")
}

func consumptionLogEvidence(log Log) (map[string]json.RawMessage, error) {
	if separateConsumptionSource(log) {
		return nil, nil
	}
	var other map[string]json.RawMessage
	if log.Other != "" && common.UnmarshalJsonStr(log.Other, &other) != nil {
		return nil, errConsumptionEvidence
	}
	if other == nil {
		other = map[string]json.RawMessage{}
	}
	isTask, _ := billingReconciliationBool(other["is_task"])
	if isTask || len(other["task_id"]) > 0 || len(other["task_billing_event"]) > 0 || billingBreakdownString(other["billing_mode"]) == "azure_batch" || billingBreakdownString(other["billing_event"]) == ArkCacheBillingMode {
		return nil, nil
	}
	if log.Id <= 0 || log.RequestId == "" {
		return nil, errConsumptionEvidence
	}
	return other, nil
}
