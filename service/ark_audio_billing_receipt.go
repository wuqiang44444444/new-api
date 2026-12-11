package service

import (
	"math"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

type arkAudioUsageDetails struct {
	Cached      *int `json:"cached_tokens"`
	Audio       *int `json:"audio_tokens"`
	CachedAudio *int `json:"audio_cached_tokens"`
}

type arkAudioUsage struct {
	Prompt     *int                  `json:"prompt_tokens"`
	Completion *int                  `json:"completion_tokens"`
	Input      *int                  `json:"input_tokens"`
	Output     *int                  `json:"output_tokens"`
	Chat       *arkAudioUsageDetails `json:"prompt_tokens_details"`
	Responses  *arkAudioUsageDetails `json:"input_tokens_details"`
}

func (u arkAudioUsage) dimensions(responses, mayContainAudio bool) (input, output, cached, audio, cachedAudio int, valid bool) {
	total, generated, details := u.Prompt, u.Completion, u.Chat
	if responses {
		total, generated, details = u.Input, u.Output, u.Responses
	}
	if total == nil || generated == nil || details == nil || details.Cached == nil ||
		(mayContainAudio && details.Audio == nil) {
		return
	}
	input, output, cached = *total, *generated, *details.Cached
	if details.Audio != nil {
		audio = *details.Audio
	}
	if details.CachedAudio != nil {
		cachedAudio = *details.CachedAudio
	}
	valid = input >= 0 && input <= math.MaxInt32 && output >= 0 && output <= math.MaxInt32 &&
		cached >= 0 && cached <= input && audio >= 0 && audio <= input &&
		cachedAudio >= 0 && cachedAudio <= min(cached, audio) && audio-cachedAudio <= input-cached
	return
}

// ObserveArkAudioBillingReceipt captures original upstream terminal quantities
// before normal relay usage synthesis. Intermediate or duplicate frames cannot
// replace evidence already accepted for the attempt.
func ObserveArkAudioBillingReceipt(info *relaycommon.RelayInfo, raw []byte, responses, stream bool) {
	state := info.ArkAudioBilling
	if state == nil || state.Receipt != nil {
		return
	}
	if responses && stream {
		raw = []byte(ojson.GetBytes(raw, "response").Raw)
	}
	var reply struct {
		Choices     []common.RawMessage `json:"choices"`
		ID          string              `json:"id"`
		Model       string              `json:"model"`
		ServiceTier string              `json:"service_tier"`
		Status      string              `json:"status"`
		Usage       arkAudioUsage       `json:"usage"`
	}
	switch {
	case common.Unmarshal(raw, &reply) != nil:
		state.Reason = "invalid_terminal_receipt"
	case reply.ID == "" || reply.Model != ArkPrefixCacheModelVersion:
		state.Reason = "unverified_provider_model"
	case !billingexpr.ValidServiceTier(reply.ServiceTier):
		state.Reason = "unverified_service_tier"
	case responses && reply.Status != "completed" && (reply.Status != "incomplete" || (!stream && len(ojson.GetBytes(raw, "output").Array()) == 0)):
		state.Reason = "response_not_billable"
	case responses && ojson.GetBytes(raw, "caching.type").String() == "enabled":
		state.Reason = "unexpected_explicit_cache"
	case !responses && !stream && len(reply.Choices) == 0:
		state.Reason = "response_not_billable"
	case !responses && stream && (reply.Choices == nil || len(reply.Choices) != 0):
		state.Reason = "missing_terminal_usage_chunk"
	default:
		input, output, cached, audio, hit, valid := reply.Usage.dimensions(responses, state.MayContainAudio)
		if !valid {
			state.Reason = "invalid_token_breakdown"
			return
		}
		// Normalize the direct Ark price dimensions. Ark's published non-audio
		// tier includes all other input modalities.
		tokens := dto.Usage{PromptTokens: input, CompletionTokens: output}
		tokens.PromptTokensDetails.CachedTokens = cached
		tokens.PromptTokensDetails.AudioTokens = audio
		tokens.PromptTokensDetails.AudioCachedTokens = &hit
		snapshot := info.TieredBillingSnapshot
		params := BuildTieredTokenParams(&tokens, false, billingexpr.UsedVarsByHash(snapshot.ExprString, snapshot.ExprHash))
		state.Receipt = &relaycommon.ArkAudioBillingReceipt{Tokens: params, ServiceTier: reply.ServiceTier}
		state.Reason = ""
	}
}

func arkAudioBillingFailure(info *relaycommon.RelayInfo, reason string) {
	if info.ArkAudioBilling == nil {
		info.ArkAudioBilling = &relaycommon.ArkAudioBillingEvidence{}
	}
	info.ArkAudioBilling.Reason = reason
}

func arkAudioBillingReceipt(info *relaycommon.RelayInfo) *relaycommon.ArkAudioBillingReceipt {
	if info.ArkAudioBilling == nil || info.ArkAudioBilling.Reason != "" {
		return nil
	}
	return info.ArkAudioBilling.Receipt
}
