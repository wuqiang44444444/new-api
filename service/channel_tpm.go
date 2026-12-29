package service

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	kitdto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const channelTPMKey = "channel_tpm_admission"

type channelTPMRequest struct {
	candidate      *model.Channel
	setup          func(*model.Channel) *types.NewAPIError
	pending        *channelTPMAdmission
	tokens         int64
	measured       bool
	unknown        bool
	fixed          bool
	skippedBinding bool
}

func channelTPMPath(c *gin.Context) bool {
	if c.Request == nil || c.Request.Method != http.MethodPost {
		return false
	}
	if _, pinned := c.Get(jsplugin.ContextKeyPinnedEndpoint); pinned || c.GetString("expected_task_plugin_key") != "" {
		return false
	}
	path := c.Request.URL.Path
	switch path {
	case "/v1/chat/completions", "/pg/chat/completions", "/v1/completions", "/v1/messages", "/v1/responses":
		return true
	}
	return isNativeGeminiAffinityPath(path) && (strings.HasSuffix(path, ":generateContent") || strings.HasSuffix(path, ":streamGenerateContent"))
}

// DeferChannelTPMSetup leaves ingress its original model and group, but does
// not rotate keys, install overrides or commit the contract's first group yet.
func DeferChannelTPMSetup(c *gin.Context, ch *model.Channel, name string, setup func(*model.Channel) *types.NewAPIError) bool {
	if !ch.LimitsInputTPM() || !channelTPMPath(c) {
		return false
	}
	common.SetContextKey(c, constant.ContextKeyOriginalModel, name)
	c.Set(channelTPMKey, &channelTPMRequest{candidate: ch, setup: setup})
	return true
}

func pendingChannelTPM(c *gin.Context) *channelTPMRequest {
	if c == nil {
		return nil
	}
	value, _ := c.Get(channelTPMKey)
	state, _ := value.(*channelTPMRequest)
	return state
}

func AwaitingChannelTPM(c *gin.Context) bool {
	state := pendingChannelTPM(c)
	return state != nil && state.candidate != nil
}

func IsChannelTPMError(err *types.NewAPIError) bool {
	return err != nil && (err.GetErrorCode() == "tpm_limit_exceeded" || err.GetErrorCode() == "tpm_capacity_unavailable")
}

func PrepareChannelTPM(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	state := pendingChannelTPM(c)
	if state == nil || state.candidate == nil {
		return nil
	}
	param := &RetryParam{Ctx: c, ModelName: info.OriginModelName, TokenGroup: info.TokenGroup, RequestPath: common.NormalizeRelayPath(c.Request.URL.Path)}
	if ActiveCustomerContract(c) == nil {
		param.TokenGroup = info.UsingGroup
	}
	selected, group, admission, apiErr := state.selectChannel(param, info, state.candidate, common.GetContextKeyString(c, constant.ContextKeyAutoGroup), true)
	if apiErr != nil {
		return apiErr
	}
	state.pending = admission
	if group != "" {
		info.UsingGroup = group
		common.SetContextKey(c, constant.ContextKeyUsingGroup, group)
	}
	setup := state.setup
	state.candidate, state.setup = nil, nil
	return setup(selected)
}

// Finish each attempt once, including early exits before the relay runs.
func ReleaseUnstartedChannelTPM(c *gin.Context) {
	if state := pendingChannelTPM(c); state != nil && state.pending != nil {
		admission := state.pending
		state.pending = nil
		admission.release(c.Request.Context())
	}
}

// SelectRelayRetryChannel is used only after native retry policy approves
// another attempt. The first attempt already owns its admission.
func SelectRelayRetryChannel(param *RetryParam, info *relaycommon.RelayInfo) (*model.Channel, string, error) {
	before := *param
	ch, group, err := CacheGetRandomSatisfiedChannel(param)
	if err != nil || !ch.LimitsInputTPM() || !channelTPMPath(param.Ctx) {
		return ch, group, err
	}
	state := pendingChannelTPM(param.Ctx)
	if state == nil {
		state = &channelTPMRequest{}
		param.Ctx.Set(channelTPMKey, state)
	}
	// Auto may already have advanced its cursor for the next attempt.
	selected, actual, admission, apiErr := state.selectChannel(&before, info, ch, group, false)
	if apiErr != nil {
		return nil, group, apiErr
	}
	state.pending = admission
	if selected.Id != ch.Id {
		*param = before
	}
	return selected, actual, nil
}

func (s *channelTPMRequest) measure(c *gin.Context, info *relaycommon.RelayInfo) {
	s.measured = true
	if info.Request == nil {
		s.unknown = true
		return
	}
	// References to provider state cannot be counted as an empty local input
	// or sent to another account merely because its capacity is available.
	switch req := info.Request.(type) {
	case *kitdto.GeneralOpenAIRequest:
		// The native estimator counts string prompts, not token-ID arrays or FIM.
		if prompts, ok := req.Prompt.([]any); ok {
			for _, prompt := range prompts {
				if _, text := prompt.(string); !text {
					s.unknown = true
				}
			}
		}
		if req.Prefix != nil || req.Suffix != nil {
			s.unknown = true
		}
		for i := range req.Messages {
			if _, text := req.Messages[i].Content.(string); text {
				continue
			}
			for _, part := range req.Messages[i].ParseContent() {
				if file := part.GetFile(); file != nil && file.FileId != "" {
					s.fixed = true
				}
			}
		}
	case *kitdto.ClaudeRequest:
		s.fixed = failoverValuePresent(gjson.ParseBytes(req.Container)) || claudeTPMReference(req.System)
		for _, message := range req.Messages {
			if claudeTPMReference(message.Content) {
				s.fixed = true
				break
			}
		}
	case *kitdto.OpenAIResponsesRequest:
		s.fixed = req.PreviousResponseID != "" || failoverValuePresent(gjson.ParseBytes(req.Conversation)) || failoverValuePresent(gjson.ParseBytes(req.Prompt)) || c.GetHeader("X-Codex-Turn-State") != ""
		if !s.fixed && len(req.Input) > 0 && req.Input[0] == '[' {
			var content failoverRequestContent
			gjson.ParseBytes(req.Input).ForEach(func(_, item gjson.Result) bool {
				inspectFailoverReferences(item, &content)
				return len(content.ownerReferences) == 0
			})
			s.fixed = len(content.ownerReferences) > 0
		}
	case *kitdto.GeminiChatRequest:
		s.fixed = req.CachedContent != "" || failoverValuePresent(gjson.ParseBytes(req.ContinuationToken))
		for _, content := range req.Contents {
			for _, part := range content.Parts {
				if part.FileData != nil {
					s.fixed = true
				}
			}
		}
	}
	if r := failoverRequestFrom(c); r != nil && len(r.content.ownerReferences) > 0 {
		s.fixed = true
	}
	if s.fixed || s.unknown {
		s.unknown = true
		return
	}
	tokens := info.GetEstimatePromptTokens()
	if !constant.CountToken {
		// The normal counter publishes prompt_tokens. Keep this routing-only
		// estimate out of billing, even when the original channel was unlimited.
		var err error
		tokens, err = countRequestToken(c, info.Request.GetTokenCountMeta(), info, false)
		if err != nil {
			s.unknown = true
			return
		}
	}
	s.tokens = int64(tokens)
	s.unknown = tokens <= 0 || s.tokens > model.MaxChannelTPM
}

// Claude document blocks are not included in the native token estimate.
// Inspect only protocol content, never arbitrary JSON inside tool arguments.
func claudeTPMReference(content any) bool {
	parts, _ := content.([]any)
	for _, part := range parts {
		block, _ := part.(map[string]any)
		source, _ := block["source"].(map[string]any)
		if block["type"] == "document" || source["file_id"] != nil || source["type"] == "file" ||
			(block["type"] == "tool_result" && claudeTPMReference(block["content"])) {
			return true
		}
	}
	return false
}

// selectChannel retries only capacity decisions, never provider calls. The
// exclusion filter lives for one round and is removed before any real retry.
func (s *channelTPMRequest) selectChannel(param *RetryParam, info *relaycommon.RelayInfo, ch *model.Channel, group string, initial bool) (*model.Channel, string, *channelTPMAdmission, *types.NewAPIError) {
	c := param.Ctx
	if !s.measured {
		s.measure(c, info)
	}
	constraints := GetChannelConstraints(c)
	_, pinned, _ := constraints.ResolvedPin()
	fixed := pinned || s.fixed || (RequestPolicy(c).SessionMode == "strict" && c.GetInt(ginKeyChannelAffinityRetryOffset) > 0)
	if r := failoverRequestFrom(c); r != nil {
		fixed = fixed || r.owner.ChannelID != 0 || (r.boundID > 0 && RequestPolicy(c).SessionMode == "strict")
	}
	var excluded map[int]bool
	var routes map[int]string
	var unavailable bool
	// If every channel is smaller than the input, back off a full window.
	retryAfter := int64(61)
	original := *param
	for ch != nil {
		if excluded[ch.Id] {
			break
		}
		if !ch.LimitsInputTPM() {
			return ch, group, nil, nil
		}
		reason := "input_capacity_exceeded"
		if s.unknown {
			unavailable = true
			reason = "input_estimate_unavailable"
		} else {
			admission, delay, err := admitInputTokens(c.Request.Context(), ch, s.tokens)
			if admission != nil {
				return ch, group, admission, nil
			}
			if delay > 0 {
				retryAfter = min(retryAfter, delay)
			}
			if err != nil {
				unavailable = true
				reason = "input_capacity_unavailable"
			}
		}
		RequestPolicy(c).AddEvent(PolicyEvent{ChannelID: ch.Id, Group: group, Decision: PolicyDecision{Source: "channel_tpm", Action: "skip", Reason: reason}})
		FinishChannelFailoverRouting(c)
		if fixed || c.Request.Context().Err() != nil {
			break
		}
		if excluded == nil {
			excluded = make(map[int]bool)
			filters := constraints.Filters
			constraints.AddFilter(dto.ChannelFilter{Kind: dto.FilterChannelTPM, ExcludedChannelIDs: excluded, RequiredInputTokens: s.tokens})
			defer func() { constraints.Filters = filters }()
		}
		excluded[ch.Id] = true
		*param = original
		if initial {
			c.Set(contractFirstGroupKey, "")
			if c.GetInt(ginKeyChannelAffinityRetryOffset) > 0 {
				s.skippedBinding = true
				c.Set(ginKeyChannelAffinityRetryOffset, 0)
				c.Set(ginKeyChannelAffinityLogInfo, nil)
			}
			if affinity, ok := c.Value(defaultAffinityContextKey).(*defaultAffinityRequest); ok {
				affinity.first, affinity.current = defaultAffinitySelection{}, defaultAffinitySelection{}
			}
		}
		if ActiveCustomerContract(c) != nil {
			// The first admitted group is not known until this round ends.
			// Read eligible contract routes once per round, not once per full channel.
			var err error
			if routes == nil {
				routes, err = customerContractRoutes(c, param.ModelName)
				if err != nil {
					unavailable = true
					break
				}
			}
			ch, group, err = selectCustomerContractRoute(param, false, routes)
			if err != nil {
				unavailable = true
				break
			}
			continue
		}
		if param.TokenGroup == "auto" && !usesAutoFailoverSupplement(param) {
			if !initial && !common.GetContextKeyBool(c, constant.ContextKeyTokenCrossGroupRetry) {
				param.TokenGroup = group
			}
			groups := GetRequestAutoGroups(c, common.GetContextKeyString(c, constant.ContextKeyUserGroup))
			for i, g := range groups {
				if g == group {
					common.SetContextKey(c, constant.ContextKeyAutoGroupIndex, i)
					break
				}
			}
		}
		var err error
		ch, group, err = CacheGetRandomSatisfiedChannel(param)
		param.TokenGroup = original.TokenGroup
		if err != nil {
			unavailable = true
			break
		}
	}
	if unavailable {
		return nil, "", nil, types.NewOpenAIError(errors.New(i18n.T(c, "channel.tpm_unavailable")), "tpm_capacity_unavailable", http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
	}
	// A failed retry selection preserves the original upstream response.
	if initial && !c.Writer.Written() {
		c.Header("Retry-After", strconv.FormatInt(retryAfter, 10))
	}
	return nil, "", nil, types.NewOpenAIError(errors.New(i18n.T(c, "channel.tpm_exhausted")), "tpm_limit_exceeded", http.StatusTooManyRequests, types.ErrOptionWithSkipRetry())
}
