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

func (f *consumptionFact) readStatement(other map[string]json.RawMessage) {
	var admin, snapshot map[string]json.RawMessage
	_ = common.Unmarshal(other["admin_info"], &admin)
	_ = common.Unmarshal(admin["statement_snapshot"], &snapshot)
	l := &f.Line
	l.OriginalQuota = consumptionValue[int64](admin["statement_original_quota"])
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
	// The tiered writer also stores estimated units and image counts. Only
	// settlement records have meters, applied request rules or confirmed usage.
	if (other["billing_mode"] == nil && other["image_count"] != nil) || snapshot["billing_tokens"] != nil || other["request_rules"] != nil || other["billing_tokens"] != nil || billingBreakdownString(other["billing_usage_status"]) == "confirmed" {
		f.Unit = billingBreakdownString(other["billing_unit"])
		l.ChargedImages = consumptionValue[int64](other["image_count"])
	}
}

func consumptionLogMeters(log Log, other map[string]json.RawMessage) consumptionMeters {
	m := consumptionMeters{Calls: 1, Input: consumptionValue[int64](other["input_tokens_total"]), Output: common.GetPointer(int64(log.CompletionTokens))}
	m.AudioInput = consumptionValue[int64](other["audio_input"])
	m.AudioOutput = consumptionValue[int64](other["audio_output"])
	m.Images = consumptionValue[int64](other["completed_image_count"])
	m.Reasoning = consumptionValue[int64](other["reasoning_tokens"])
	var admin, split map[string]json.RawMessage
	_ = common.Unmarshal(other["admin_info"], &admin)
	_ = common.Unmarshal(admin["image_token_usage"], &split)
	m.ImageInput = consumptionValue[int64](split["image_input"])
	m.ImageOutput = consumptionValue[int64](split["image_output"])
	logCache(&m, other)
	return m
}

// AppID is the proven historical application. Never resolve it from today's
// token owner. A nil result means the evidence belongs to a different source.
func consumptionFromLog(log Log, appID int, receipt *UpstreamUsageReceipt) (*consumptionFact, error) {
	other, err := consumptionLogEvidence(log)
	if err != nil || other == nil {
		return nil, err
	}
	test := isNativeChannelTestLog(log.Type, log.TokenId, log.TokenName, log.Content)
	delivered := usageConsumeResult(other) == usageResultSuccess
	if !delivered && log.Quota == 0 {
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
		l.Upstream.Calls = 1
		if reported {
			l.Upstream = consumptionLogMeters(log, other)
			l.Upstream.Input = common.GetPointer(int64(log.PromptTokens))
		}
		l.UpstreamFinishedAt = log.CreatedAt
		l.Group.UserID, l.Group.AppID = 0, 0
	} else {
		if appID <= 0 || log.UserId <= 0 {
			return nil, errConsumptionEvidence
		}
		f.CustomerName, f.TokenName = log.Username, log.TokenName
		f.Key = []any{"sync", log.UserId, appID, log.RequestId}
		f.readStatement(other)
		l.FinalQuota = common.GetPointer(int64(log.Quota))
		l.Customer.Calls = 1
		l.Customer.Images = consumptionValue[int64](other["completed_image_count"])
		var tokens map[string]json.RawMessage
		if common.Unmarshal(other["billing_tokens"], &tokens) == nil {
			for i, p := range l.Customer.tokens() {
				key := [...]string{"p", "c", "cr", "cc", "cc1h", "cc12h", "img", "img_cr", "img_o", "ai", "ai_cr", "ao"}[i]
				*p = consumptionValue[billedTokens](tokens[key])
			}
		}
		l.Interrupted = log.IsStream && source.StreamStatus.EndReason == "client_gone"
		if delivered {
			l.Upstream.Calls = 1
		}
		if reported && (delivered || source.StreamStatus.ResponseStatus == "completed") {
			l.Upstream = consumptionLogMeters(log, other)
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

// Read one bounded page from the canonical hot/archived log view. The caller
// owns the batch budget. An unavailable archive is never an empty page.
func readConsumptionLogPage(ctx context.Context, db *gorm.DB, start, end int64, after logPageCursor, limit int) ([]Log, error) {
	if start <= 0 || end <= start || limit <= 0 {
		return nil, errConsumptionEvidence
	}
	scope := archiveLogScope{filter: LogFilter{Type: LogTypeConsume}, after: after, limit: limit}
	src, closeRead, err := archiveReadDB(context.WithValue(ctx, archiveLogScopeKey{}, scope), db, start, end-1, 0)
	if err != nil {
		return nil, err
	}
	defer closeRead()
	q := src.Where("created_at >= ? AND created_at < ? AND type = ?", start, end, LogTypeConsume)
	if after.Time > 0 {
		q = q.Where("created_at <= ? AND (created_at < ? OR id < ?)", after.Time, after.Time, after.ID)
	}
	var rows []Log
	err = q.Order("created_at DESC, id DESC").Limit(limit).Find(&rows).Error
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
