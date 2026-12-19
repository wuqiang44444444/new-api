package model

import (
	"encoding/json"
	"math"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/minimaxlink"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/types"
)

// Read only the task columns used by reports. In particular, historical
// properties.input and request payloads need not match today's request DTO.
type consumptionTaskRow struct {
	ID, FinishTime                                    int64
	UserId, AppID, ChannelId, Quota, VideoRefundQuota int
	Platform                                          constant.TaskPlatform
	Status                                            TaskStatus
	BillingState                                      TaskBillingState
	VideoRefundState                                  string
	Properties, PrivateData                           []byte
}

func (row consumptionTaskRow) task() Task {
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
		var billing, async, image map[string]json.RawMessage
		if common.Unmarshal(data["billing_context"], &billing) == nil && billing != nil {
			b := &TaskBillingContext{
				ContractFact:          consumptionValue[types.ContractBillingFact](billing["contract_fact"]),
				TieredSnapshot:        consumptionValue[billingexpr.BillingSnapshot](billing["tiered_snapshot"]),
				SettlementCalculation: consumptionValue[billingexpr.Calculation](billing["settlement_calculation"]),
			}
			_ = common.Unmarshal(billing["per_call_billing"], &b.PerCallBilling)
			_ = common.Unmarshal(billing["group_ratio"], &b.GroupRatio)
			p.BillingContext = b
		}
		if common.Unmarshal(data["async_billing"], &async) == nil && async != nil {
			a := &TaskAsyncBillingContext{
				TieredSnapshot: consumptionValue[billingexpr.BillingSnapshot](async["tiered_snapshot"]),
				Calculation:    consumptionValue[billingexpr.Calculation](async["calculation"]),
			}
			_ = common.Unmarshal(async["calculation_source"], &a.CalculationSource)
			_ = common.Unmarshal(async["official_usage"], &a.OfficialUsage)
			// actual_tokens is omitted for a reported zero.
			if len(async["actual_tokens"]) == 0 || common.Unmarshal(async["actual_tokens"], &a.ActualTokens) == nil {
				_ = common.Unmarshal(async["actual_usage_reported"], &a.ActualUsageReported)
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
	return t
}

func (f *consumptionFact) applyContract(c *types.ContractBillingFact) {
	if c == nil {
		return
	}
	f.Line.ContractID, f.Line.ContractVersion = int64(c.ContractId), c.ContractVersion
	f.Line.ContractRatio = common.GetPointer(float64(c.RatioUnits) / float64(types.CustomerContractRatioScale))
}

func (f *consumptionFact) applyCalculation(c *billingexpr.Calculation) {
	if c == nil {
		return
	}
	f.Unit = string(c.BillingUnit)
	if c.OriginalQuota != nil {
		f.Line.OriginalQuota = common.GetPointer(int64(*c.OriginalQuota))
	}
	if c.ImageCount != nil {
		f.Line.ChargedImages = common.GetPointer(int64(*c.ImageCount))
	}
}

func consumptionFromTask(t *Task, legacy *int64) (*consumptionFact, error) {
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
	switch {
	case t.VideoRefundState == "refunded":
		if t.BillingState == TaskBillingStateSettled {
			l.FinalQuota = common.GetPointer(int64(t.VideoRefundQuota))
		}
	case t.BillingState == TaskBillingStateSettled:
		l.FinalQuota = common.GetPointer(int64(t.Quota))
	case t.BillingState == TaskBillingStatePending || t.BillingState == TaskBillingStateAwaitingUsage || t.BillingState == TaskBillingStateDebt || t.BillingState == TaskBillingStateFailed:
		l.Waiting = waitSettlement
	case t.BillingState == "":
		l.FinalQuota = legacy
	}
	f.SkipCharge = t.Status != TaskStatusSuccess && (l.FinalQuota == nil || *l.FinalQuota == 0)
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
	var calc *billingexpr.Calculation
	if b := t.PrivateData.BillingContext; b != nil {
		f.applyContract(b.ContractFact)
		if b.PerCallBilling {
			f.Mode = BillingReconciliationModePerCall
		}
		snap, calc = b.TieredSnapshot, b.SettlementCalculation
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
		if a.CalculationSource == "settlement" {
			calc = a.Calculation
		}
		if a.ActualUsageReported {
			l.Upstream.TaskTokens = common.GetPointer(int64(a.ActualTokens))
			if calc != nil && calc.BillingUnit == billingexpr.BillingUnitToken {
				l.Customer.TaskTokens = common.GetPointer(int64(a.ActualTokens))
			}
		}
		if seconds, ok := a.OfficialUsage[minimaxlink.OfficialOutputSeconds]; ok {
			l.Customer.SecondsMicros = common.GetPointer(int64(math.Round(seconds * 1e6)))
			l.Upstream.SecondsMicros = common.GetPointer(int64(math.Round(seconds * 1e6)))
		}
	}
	if snap != nil {
		f.Expression = snap.ExprString
		l.GroupRatio = &snap.GroupRatio
	}
	f.applyCalculation(calc)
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
	}
	return f, nil
}
