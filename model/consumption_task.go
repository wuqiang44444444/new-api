package model

import (
	"encoding/json"
	"math"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/minimaxlink"
	"github.com/QuantumNous/new-api/pkg/modelarkusage"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/types"
)

// Read only the task columns used by reports. In particular, historical
// properties.input and request payloads need not match today's request DTO.
type consumptionTaskRow struct {
	ID, FinishTime                                    int64
	UserId, AppID, ChannelId, Quota, VideoRefundQuota int
	QuotaMissing, VideoRefundQuotaMissing             bool
	Platform                                          constant.TaskPlatform
	Status                                            TaskStatus
	BillingState                                      TaskBillingState
	VideoRefundState                                  string
	Properties, PrivateData                           []byte
}

// The report only needs these independent settlement fields. A damaged
// unit must not qualify as an omitted unit for video or Batch classification.
type consumptionSettlement struct {
	unit        string
	invalidUnit bool
	images      *int64
	original    *int64
}

func readConsumptionSettlement(raw []byte) consumptionSettlement {
	if len(raw) == 0 {
		return consumptionSettlement{}
	}
	var fields *struct {
		Unit          json.RawMessage `json:"billing_unit"`
		OriginalQuota json.RawMessage `json:"original_quota"`
		Images        json.RawMessage `json:"image_count"`
	}
	if common.Unmarshal(raw, &fields) != nil || fields == nil {
		return consumptionSettlement{invalidUnit: true}
	}
	c := consumptionSettlement{
		original: consumptionValue[int64](fields.OriginalQuota),
		images:   consumptionValue[int64](fields.Images),
	}
	if fields.Unit != nil {
		unit := consumptionValue[string](fields.Unit)
		if unit == nil {
			c.invalidUnit = true
		} else {
			c.unit = *unit
		}
	}
	return c
}

type consumptionTask struct {
	Task
	image                            map[string]json.RawMessage
	settlement                       consumptionSettlement
	quotaMissing, refundQuotaMissing bool
	nativeSettled                    bool
}

const consumptionTaskColumns = "id,finish_time,user_id,app_id,channel_id,quota,video_refund_quota,platform,status,billing_state,video_refund_state,properties,private_data," +
	"quota IS NULL AS quota_missing,video_refund_quota IS NULL AS video_refund_quota_missing"

func (row consumptionTaskRow) task() consumptionTask {
	var calculation json.RawMessage
	var nativeSettled bool
	var image map[string]json.RawMessage
	t := Task{ID: row.ID, FinishTime: row.FinishTime, UserId: row.UserId, AppID: row.AppID,
		ChannelId: row.ChannelId, Quota: row.Quota, Platform: row.Platform, Status: row.Status, BillingState: row.BillingState}
	t.VideoRefundState, t.VideoRefundQuota = row.VideoRefundState, row.VideoRefundQuota
	var names struct {
		Origin   string `json:"origin_model_name"`
		Upstream string `json:"upstream_model_name"`
	}
	_ = common.Unmarshal(row.Properties, &names)
	t.Properties.OriginModelName, t.Properties.UpstreamModelName = names.Origin, names.Upstream
	var data map[string]json.RawMessage
	if common.Unmarshal(row.PrivateData, &data) == nil {
		p := &t.PrivateData
		_ = common.Unmarshal(data["app_id"], &p.AppID)
		_ = common.Unmarshal(data["token_id"], &p.TokenId)
		_ = common.Unmarshal(data["video_upstream_protocol"], &p.VideoUpstreamProtocol)
		_ = common.Unmarshal(data["video_upstream_query_base_url"], &p.VideoUpstreamQueryBaseURL)
		p.RequestPlugins = consumptionValue[TaskRequestPlugins](data["request_plugins"])
		p.Execution = consumptionValue[TaskExecutionSnapshot](data["execution"])
		if raw := data["modelark_usage"]; raw != nil {
			// Unrelated display fields must not suppress a reported prompt count.
			var usage struct {
				PromptTokens *int `json:"prompt_tokens"`
			}
			if common.Unmarshal(raw, &usage) == nil && usage.PromptTokens != nil {
				p.ModelArkUsage = &modelarkusage.Display{PromptTokens: usage.PromptTokens}
			}
		}
		var billing, async map[string]json.RawMessage
		if common.Unmarshal(data["billing_context"], &billing) == nil && billing != nil {
			b := &TaskBillingContext{
				ContractFact:   consumptionValue[types.ContractBillingFact](billing["contract_fact"]),
				TieredSnapshot: consumptionValue[billingexpr.BillingSnapshot](billing["tiered_snapshot"]),
			}
			_ = common.Unmarshal(billing["per_call_billing"], &b.PerCallBilling)
			_ = common.Unmarshal(billing["group_ratio"], &b.GroupRatio)
			p.BillingContext = b
			calculation = billing["settlement_calculation"]
			var settled struct {
				Quota *int64 `json:"quota"`
			}
			version := consumptionValue[int](billing["settlement_calculation_version"])
			nativeSettled = version != nil && *version > 0 && common.Unmarshal(calculation, &settled) == nil && settled.Quota != nil
		}
		if common.Unmarshal(data["async_billing"], &async) == nil && async != nil {
			a := &TaskAsyncBillingContext{
				TieredSnapshot: consumptionValue[billingexpr.BillingSnapshot](async["tiered_snapshot"]),
			}
			_ = common.Unmarshal(async["state"], &a.State)
			_ = common.Unmarshal(async["calculation_source"], &a.CalculationSource)
			_ = common.Unmarshal(async["official_usage"], &a.OfficialUsage)
			// actual_tokens is omitted for a reported zero.
			if len(async["actual_tokens"]) == 0 || (string(async["actual_tokens"]) != "null" && common.Unmarshal(async["actual_tokens"], &a.ActualTokens) == nil) {
				_ = common.Unmarshal(async["actual_usage_reported"], &a.ActualUsageReported)
			}
			if a.CalculationSource == "settlement" {
				calculation = async["calculation"]
			}
			p.AsyncBilling = a
		}
		if common.Unmarshal(data["image_task"], &image) == nil && image != nil {
			img := &TaskImageExecutionData{
				Usage:           consumptionValue[dto.Usage](image["usage"]),
				InputTokenUsage: consumptionValue[dto.ImageTokenUsage](image["input_token_usage"]),
			}
			_ = common.Unmarshal(image["channel_base_url"], &img.ChannelBaseUrl)
			_ = common.Unmarshal(image["image_count"], &img.ImageCount)
			p.ImageTask = img
		}
	}
	return consumptionTask{Task: t, image: image, settlement: readConsumptionSettlement(calculation), quotaMissing: row.QuotaMissing, refundQuotaMissing: row.VideoRefundQuotaMissing, nativeSettled: nativeSettled}
}

func (f *consumptionFact) applyContract(c *types.ContractBillingFact) {
	if c == nil {
		return
	}
	f.Line.ContractID, f.Line.ContractVersion = int64(c.ContractId), c.ContractVersion
	f.Line.ContractRatio = common.GetPointer(float64(c.RatioUnits) / float64(types.CustomerContractRatioScale))
}

func consumptionFromTask(t *consumptionTask, legacy *consumptionLegacyCharge) (*consumptionFact, error) {
	if t.Platform == constant.TaskPlatformAzureBatch {
		return nil, nil
	}
	switch t.Status {
	case TaskStatusSuccess, TaskStatusCancelled, TaskStatusFailure, TaskStatusExpired, TaskStatusProviderContractFailure:
	default:
		return nil, nil
	}
	f := &consumptionFact{Key: []any{"task", t.ID}, Model: t.Properties.OriginModelName, Provider: t.Properties.UpstreamModelName}
	l := &f.Line
	settled := t.BillingState == TaskBillingStateSettled ||
		t.BillingState == "" && (t.nativeSettled || t.PrivateData.AsyncBilling != nil && t.PrivateData.AsyncBilling.State == TaskBillingStateSettled)
	switch {
	case settled:
		l.OriginalQuota = t.settlement.original
		if t.VideoRefundState == "refunded" {
			if !t.refundQuotaMissing {
				l.FinalQuota = common.GetPointer(int64(t.VideoRefundQuota))
			}
		} else if !t.quotaMissing {
			l.FinalQuota = common.GetPointer(int64(t.Quota))
		}
	case t.BillingState == TaskBillingStatePending || t.BillingState == TaskBillingStateAwaitingUsage || t.BillingState == TaskBillingStateDebt || t.BillingState == TaskBillingStateFailed:
		l.Waiting = waitSettlement
	case t.BillingState == "" && legacy != nil:
		l.FinalQuota = legacy.quota
	}
	charged := l.FinalQuota != nil && *l.FinalQuota != 0
	f.SkipCharge = t.Status != TaskStatusSuccess && !charged
	if t.ID <= 0 || t.FinishTime <= 0 || t.applicationID() <= 0 || t.UserId <= 0 {
		return nil, errConsumptionEvidence
	}
	l.SourceID, l.FinishedAt = t.ID, t.FinishTime
	l.Group = consumptionGroup{UserID: t.UserId, AppID: t.applicationID(), TokenID: t.PrivateData.TokenId, ChannelID: t.ChannelId}
	if !f.SkipCharge {
		l.Customer.Calls = 1
	}
	if t.Status == TaskStatusSuccess {
		l.Upstream.Calls = 1
	}
	if names := t.PrivateData.RequestPlugins; names != nil {
		f.CustomerName, f.TokenName = names.Username, names.TokenName
	}
	if e := t.PrivateData.Execution; e != nil && e.TaskPlugin != nil {
		f.Plugin = e.TaskPlugin.Key
	}
	f.Protocol = string(t.PrivateData.VideoUpstreamProtocol)
	f.Address = t.PrivateData.VideoUpstreamQueryBaseURL
	var snap *billingexpr.BillingSnapshot
	f.Unit, l.ChargedImages = t.settlement.unit, t.settlement.images
	if b := t.PrivateData.BillingContext; b != nil {
		f.applyContract(b.ContractFact)
		if b.PerCallBilling {
			f.Mode = BillingReconciliationModePerCall
		}
		snap = b.TieredSnapshot
		// TaskBillingContext omits a zero group_ratio. The tiered snapshot
		// below records the field even when it is zero.
		if b.GroupRatio != 0 {
			l.GroupRatio = &b.GroupRatio
		}
	}
	if a := t.PrivateData.AsyncBilling; a != nil {
		if a.TieredSnapshot != nil {
			snap = a.TieredSnapshot
		}
		if a.ActualUsageReported {
			l.Upstream.TaskTokens = common.GetPointer(int64(a.ActualTokens))
			if t.BillingState == TaskBillingStateSettled && f.Mode != BillingReconciliationModePerCall && f.Unit == "token" {
				l.Customer.TaskTokens = common.GetPointer(int64(a.ActualTokens))
			}
		}
		if seconds, ok := a.OfficialUsage[minimaxlink.OfficialOutputSeconds]; ok {
			l.Upstream.SecondsMicros = common.GetPointer(int64(math.Round(seconds * 1e6)))
		}
	}
	if snap != nil {
		f.Expression = snap.ExprString
		l.GroupRatio = &snap.GroupRatio
	}
	if img := t.PrivateData.ImageTask; img != nil {
		f.Address = img.ChannelBaseUrl
		if t.Status == TaskStatusSuccess && img.ImageCount > 0 {
			l.Customer.Images = common.GetPointer(int64(img.ImageCount))
		}
		if split := img.InputTokenUsage; split != nil {
			if split.ImageInput != nil {
				l.Upstream.ImageInput = common.GetPointer(int64(*split.ImageInput))
			}
			if split.ImageOutput != nil {
				l.Upstream.ImageOutput = common.GetPointer(int64(*split.ImageOutput))
			}
		}
		if u := img.Usage; u != nil {
			l.Upstream.Input = common.GetPointer(int64(u.PromptTokens))
			l.Upstream.Output = common.GetPointer(int64(u.CompletionTokens))
			taskCache(&l.Upstream, u)
		}
	} else if usage := t.PrivateData.ModelArkUsage; usage != nil && usage.PromptTokens != nil {
		l.Upstream.Input = common.GetPointer(int64(*usage.PromptTokens))
	}
	return f, nil
}

func (l *consumptionDetail) readImageUsage(image map[string]json.RawMessage) {
	var usage, details, tiers, split map[string]json.RawMessage
	_ = common.Unmarshal(image["usage"], &usage)
	_ = common.Unmarshal(image["input_token_usage"], &split)
	_ = common.Unmarshal(usage["prompt_tokens_details"], &details)
	_ = common.Unmarshal(details["cache_write_tokens_details"], &tiers)
	m := &l.Usage
	m.PromptTokens = consumptionValue[int64](usage["prompt_tokens"])
	m.CompletionTokens = consumptionValue[int64](usage["completion_tokens"])
	m.ImageInputTokens = consumptionValue[int64](split["image_input"])
	m.ImageOutputTokens = consumptionValue[int64](split["image_output"])
	if n := consumptionValue[int64](details["cached_tokens"]); n != nil {
		m.CacheReadTokens = consumptionCacheCount(*n, consumptionValue[bool](usage["cache_read_tokens_reported"]))
	}
	// The aggregate report flag does not attest to individual TTLs.
	ttl := func(raw json.RawMessage) *int64 {
		if n := consumptionValue[int64](raw); n != nil {
			return consumptionCacheCount(*n, nil)
		}
		return nil
	}
	l.Customer.Write5m = ttl(usage["claude_cache_creation_5_m_tokens"])
	l.Customer.Write30m = ttl(tiers["ttl_30m_tokens"])
	m.CacheWrite1hTokens = ttl(usage["claude_cache_creation_1_h_tokens"])
	m.CacheWrite12hTokens = ttl(tiers["ttl_12h_tokens"])
	reported := consumptionValue[bool](usage["cache_write_tokens_reported"])
	if reported != nil && !*reported {
		return
	}
	// The three aliases can overlap. Only a single populated field is unambiguous.
	var total int64
	for _, key := range []string{"cached_creation_tokens", "cache_write_tokens", "cache_creation_input_tokens"} {
		if raw, ok := details[key]; ok {
			n := consumptionValue[int64](raw)
			if n == nil || (*n != 0 && total != 0) {
				return
			}
			if *n != 0 {
				total = *n
			}
		}
	}
	m.CacheWriteTokens = consumptionCacheCount(total, reported)
}
