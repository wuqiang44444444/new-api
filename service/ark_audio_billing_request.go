package service

import (
	"bytes"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"

	"github.com/MoeForge/moego/base64"
	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

const (
	arkAudioTokensPerSecond = 6.25
	arkMaxAudioSeconds      = 120 * 60
	arkMaxInputTokens       = 1024 * 1024
	arkMaxAudioBytes        = 25 * 1024 * 1024
)

var arkAudioFileID = regexp.MustCompile(`^file-[A-Za-z0-9_-]{1,180}$`)
var arkAudioEndpointID = regexp.MustCompile(`^ep-[A-Za-z0-9-]{1,180}$`)

func ValidateArkAudioBillingRoute(info *relaycommon.RelayInfo, channelType int) *types.NewAPIError {
	if !info.UsesArkAudioBilling() {
		return nil
	}
	if channelType != constant.ChannelTypeVolcEngine || info.ClientWs != nil ||
		(info.RelayMode != relayconstant.RelayModeChatCompletions && info.RelayMode != relayconstant.RelayModeResponses) ||
		(info.RelayFormat != types.RelayFormatOpenAI && info.RelayFormat != types.RelayFormatOpenAIResponses) {
		return arkAudioRequestError("audio cache pricing requires direct Ark Chat Completions or Responses")
	}
	return nil
}

func arkAudioRequestError(message string) *types.NewAPIError {
	return types.NewErrorWithStatusCode(errors.New(message), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
}

// PrepareArkAudioBillingRequest inspects the final egress payload, not the
// original client request. It reserves uncached media before Ark sees it.
func PrepareArkAudioBillingRequest(c *gin.Context, info *relaycommon.RelayInfo, body io.Reader) (io.Reader, *types.NewAPIError) {
	if !info.UsesArkAudioBilling() {
		return body, nil
	}
	if err := ValidateArkAudioBillingRoute(info, info.GetChannelType()); err != nil {
		return nil, err
	}
	base := strings.TrimRight(info.ChannelBaseUrl, "/")
	if base != "" && base != setting.ArkCacheBaseURL {
		return nil, arkAudioRequestError("audio cache pricing requires the official Ark inference endpoint")
	}

	raw, err := io.ReadAll(body)
	if err != nil {
		return nil, arkAudioRequestError("cannot read the inference request for audio pricing")
	}
	var wire struct {
		Model       string            `json:"model"`
		ServiceTier string            `json:"service_tier"`
		PreviousID  string            `json:"previous_response_id"`
		Store       *bool             `json:"store"`
		Stream      bool              `json:"stream"`
		Caching     common.RawMessage `json:"caching"`
	}
	if err := common.Unmarshal(raw, &wire); err != nil ||
		(wire.Model != ArkPrefixCacheModelVersion && !arkAudioEndpointID.MatchString(wire.Model)) ||
		strings.HasPrefix(info.GetUpstreamModelName(), "bot") {
		return nil, arkAudioRequestError("audio cache pricing requires a Seed 2.1 Lite model or Ark endpoint")
	}
	if wire.ServiceTier != "" && !billingexpr.ValidServiceTier(wire.ServiceTier) && wire.ServiceTier != "auto" {
		return nil, arkAudioRequestError("the requested service tier cannot be billed by this pricing contract")
	}
	snapshot := info.TieredBillingSnapshot
	used := billingexpr.UsedVarsByHash(snapshot.ExprString, snapshot.ExprHash)
	if !used["service_tier"] && (wire.ServiceTier == "fast" || wire.ServiceTier == "flex") {
		return nil, arkAudioRequestError("the pricing contract only covers the default service tier")
	}
	isResponses := info.RelayMode == relayconstant.RelayModeResponses
	cache := ojson.GetBytes(wire.Caching, "type").String()
	if cache == "enabled" || (len(wire.Caching) != 0 && string(wire.Caching) != "null" && cache != "disabled") ||
		ojson.GetBytes(raw, "cache_control").Exists() {
		return nil, arkAudioRequestError("this audio pricing contract requires implicit caching")
	}
	if isResponses && wire.ServiceTier == "flex" && (wire.Store == nil || *wire.Store) {
		return nil, arkAudioRequestError("Ark flex Responses requires store=false")
	}
	if !isResponses && wire.Stream {
		raw, err = ojson.SetBytes(raw, "stream_options.include_usage", true)
		if err != nil {
			return nil, arkAudioRequestError("cannot request terminal Ark usage")
		}
	}

	parts := arkInferenceMediaParts(raw, isResponses)
	var audioSeconds, videoSeconds float64
	// Key metadata lookup and response history stay on the selected Ark
	// credential. Customer-supplied metadata cannot be used as evidence.
	for _, part := range parts {
		seconds, err := arkMediaDuration(c, info.ApiKey, part)
		if err != nil {
			return nil, arkAudioRequestError(err.Error())
		}
		if part.video {
			videoSeconds += seconds
		} else {
			audioSeconds += seconds
		}
		if audioSeconds > arkMaxAudioSeconds || (audioSeconds+videoSeconds)*arkAudioTokensPerSecond > arkMaxInputTokens {
			return nil, arkAudioRequestError("audio duration or cumulative token limit exceeded")
		}
	}

	var historicalOther, historicalAudio int
	if isResponses && wire.PreviousID != "" {
		reply, _, err := SendArkCacheRequest(c.Request.Context(), info.ApiKey, http.MethodGet, wire.PreviousID, nil)
		var priorUsage arkAudioUsage
		if err != nil || reply.ID != wire.PreviousID || !reply.Store || reply.Caching.Type == "enabled" ||
			(reply.Status != "completed" && reply.Status != "incomplete") ||
			(reply.Model != wire.Model && reply.Model != ArkPrefixCacheModelVersion) ||
			common.Unmarshal(reply.Usage, &priorUsage) != nil {
			return nil, arkAudioRequestError("previous Ark response context cannot be verified")
		}
		input, output, _, audio, _, valid := priorUsage.dimensions(true, true)
		if !valid || input > arkMaxInputTokens || output > arkMaxInputTokens-input {
			return nil, arkAudioRequestError("previous Ark response usage cannot be verified")
		}
		historicalOther, historicalAudio = input-audio+output, audio
	}

	meta, err := arkNonAudioTokenMeta(raw, isResponses)
	if err != nil {
		return nil, arkAudioRequestError("cannot estimate non-audio input")
	}
	inputTokens, err := CountRequestToken(c, meta, info)
	if err != nil {
		return nil, arkAudioRequestError("cannot estimate non-audio input")
	}
	audioTokens := int(math.Ceil((audioSeconds+videoSeconds)*arkAudioTokensPerSecond)) + historicalAudio
	if inputTokens < 0 || inputTokens > arkMaxInputTokens || inputTokens+historicalOther+audioTokens > arkMaxInputTokens {
		return nil, arkAudioRequestError("cumulative input token limit exceeded")
	}

	requestInput := billingexpr.RequestInput{}
	if info.BillingRequestInput != nil {
		requestInput = *info.BillingRequestInput
	}
	requestInput.RecordCalculation = false
	ordinary := inputTokens + historicalOther
	tokens := billingexpr.TokenParams{P: float64(ordinary), AI: float64(audioTokens), Len: float64(ordinary + audioTokens)}
	if !used["ai"] {
		tokens.P += tokens.AI
	}
	rawCost, trace, err := billingexpr.EstimateOnlineTier(snapshot.ExprString, snapshot.ExprHash, tokens, requestInput, wire.ServiceTier)
	if err != nil || trace.BillingUnit != billingexpr.BillingUnitToken || math.IsNaN(rawCost) || math.IsInf(rawCost, 0) || rawCost < 0 {
		return nil, arkAudioRequestError("cannot reserve the configured audio token price")
	}
	beforeGroup := rawCost / 1_000_000 * snapshot.QuotaPerUnit * snapshot.PreConsumeMultiplier
	afterGroup := beforeGroup * snapshot.GroupRatio
	if math.IsNaN(afterGroup) || math.IsInf(afterGroup, 0) || afterGroup < 0 {
		return nil, arkAudioRequestError("audio reservation exceeds the supported quota")
	}
	afterContract, err := ApplyCustomerContractRatio(decimal.NewFromFloat(afterGroup), info.ContractBillingFact)
	if err != nil {
		return nil, arkAudioRequestError("cannot reserve the contracted audio token price")
	}
	target, err := common.QuotaFromDecimalStrict(afterContract.Ceil())
	if err != nil {
		return nil, arkAudioRequestError("audio reservation exceeds the supported quota")
	}
	info.ForcePreConsume = true
	if target > 0 || info.Billing != nil {
		if apiErr := PreConsumeBilling(c, target, info); apiErr != nil {
			return nil, apiErr
		}
	}
	info.SetEstimatePromptTokens(ordinary + audioTokens)
	info.ArkAudioBilling = &relaycommon.ArkAudioBillingEvidence{MayContainAudio: len(parts) != 0 || historicalAudio > 0}
	return bytes.NewReader(raw), nil
}

type arkInferenceMedia struct {
	data, format, fileID string
	video                bool
}

func arkInferenceMediaParts(raw []byte, responses bool) []arkInferenceMedia {
	var media []arkInferenceMedia
	add := func(item ojson.Result) {
		kind := item.Get("type").String()
		if kind != "input_audio" && kind != "audio_url" && kind != "input_video" && kind != "video_url" {
			return
		}
		part := arkInferenceMedia{video: kind == "input_video" || kind == "video_url"}
		if part.video {
			part.data = item.Get("video_url.url").String()
		} else {
			part.data = item.Get("input_audio.data").String()
			part.format = item.Get("input_audio.format").String()
		}
		for _, field := range []string{"audio_url", "video_url", "input_audio.url"} {
			if value := item.Get(field); part.data == "" && value.Type == ojson.String {
				part.data = value.String()
			}
		}
		for _, field := range []string{"file_id", "input_audio.file_id", "video_url.file_id", "audio_url.file_id"} {
			if part.fileID == "" {
				part.fileID = item.Get(field).String()
			}
		}
		media = append(media, part)
	}
	field := "messages"
	if responses {
		field = "input"
	}
	for _, item := range ojson.GetBytes(raw, field).Array() {
		add(item)
		for _, content := range item.Get("content").Array() {
			add(content)
		}
	}
	return media
}

func arkNonAudioTokenMeta(raw []byte, responses bool) (*types.TokenCountMeta, error) {
	var input interface{ GetTokenCountMeta() *types.TokenCountMeta } = &dto.GeneralOpenAIRequest{}
	if responses {
		input = &dto.OpenAIResponsesRequest{}
	}
	if err := common.Unmarshal(raw, input); err != nil {
		return nil, err
	}
	meta := input.GetTokenCountMeta()
	var files []*types.FileMeta
	for _, file := range meta.Files {
		if file.FileType != types.FileTypeAudio {
			files = append(files, file)
		}
	}
	meta.Files = files
	return meta, nil
}

func arkMediaDuration(c *gin.Context, credential string, part arkInferenceMedia) (float64, error) {
	maxBytes := int64(arkMaxAudioBytes)
	if part.video {
		maxBytes = min(int64(constant.MaxFileDownloadMB), 50) * 1024 * 1024
	}
	if part.fileID != "" {
		if part.data != "" || !arkAudioFileID.MatchString(part.fileID) {
			return 0, errors.New("invalid Ark media file reference")
		}
		return arkFileDuration(c, credential, part)
	}
	var data []byte
	var err error
	var contentType string
	ext := "." + strings.ToLower(part.format)
	if strings.HasPrefix(part.data, "https://") || strings.HasPrefix(part.data, "http://") {
		target, err := url.Parse(part.data)
		if err != nil || target.User != nil || ValidateSSRFProtectedFetchURL(part.data) != nil {
			return 0, errors.New("audio or video URL did not pass media validation")
		}
		request, err := http.NewRequestWithContext(c.Request.Context(), http.MethodGet, part.data, nil)
		if err != nil {
			return 0, errors.New("invalid audio or video URL")
		}
		resp, err := GetSSRFProtectedHTTPClient().Do(request)
		if err != nil {
			return 0, errors.New("cannot read media URL for audio pricing")
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK || resp.ContentLength > maxBytes {
			return 0, errors.New("media URL inaccessible or exceeds its size limit")
		}
		data, err = io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
		if err != nil {
			return 0, errors.New("cannot read media URL for audio pricing")
		}
		ext = path.Ext(target.Path)
		contentType = resp.Header.Get("Content-Type")
	} else {
		encoded := part.data
		if strings.HasPrefix(encoded, "data:") {
			header, payload, ok := strings.Cut(encoded, ",")
			if !ok || !strings.HasSuffix(header, ";base64") {
				return 0, errors.New("invalid base64 media URI")
			}
			contentType, encoded = strings.TrimSuffix(strings.TrimPrefix(header, "data:"), ";base64"), payload
		}
		if int64(len(encoded)) > (maxBytes+2)/3*4 {
			return 0, errors.New("base64 media exceeds its size limit")
		}
		data, err = base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return 0, errors.New("invalid base64 media")
		}
	}
	if len(data) == 0 || int64(len(data)) > maxBytes {
		return 0, errors.New("media is empty or exceeds its size limit")
	}
	if byMIME := arkMediaExtension(contentType); byMIME != "" {
		ext = byMIME
	}
	if ext == "" || ext == "." {
		ext = arkMediaExtension(http.DetectContentType(data))
	}
	if ext == ".mov" {
		ext = ".mp4"
	}
	seconds, err := common.GetAudioDuration(c.Request.Context(), bytes.NewReader(data), ext)
	if err != nil || math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds <= 0 {
		return 0, errors.New("media duration cannot be verified for audio pricing")
	}
	return seconds, nil
}

func arkMediaExtension(mimeType string) string {
	mimeType, _, _ = strings.Cut(mimeType, ";")
	switch mimeType {
	case "audio/wav", "audio/x-wav", "audio/wave":
		return ".wav"
	case "audio/mpeg", "audio/mp3":
		return ".mp3"
	case "audio/mp4", "audio/m4a", "audio/x-m4a":
		return ".m4a"
	case "audio/aac", "audio/x-aac":
		return ".aac"
	case "audio/ogg", "application/ogg":
		return ".ogg"
	case "audio/flac", "audio/x-flac":
		return ".flac"
	case "video/mp4", "video/quicktime":
		return ".mp4"
	case "audio/webm", "video/webm":
		return ".webm"
	}
	return ""
}

func arkFileDuration(c *gin.Context, credential string, part arkInferenceMedia) (float64, error) {
	unverified := errors.New("Ark file metadata does not verify media duration")
	target := setting.ArkCacheRequestBaseURL() + "/api/v3/files/" + part.fileID
	req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodGet, target, nil)
	if err != nil {
		return 0, unverified
	}
	req.Header.Set("Authorization", "Bearer "+credential)
	resp, err := arkCacheClient.Do(req)
	if err != nil {
		return 0, unverified
	}
	defer resp.Body.Close()
	var file struct {
		ID       string   `json:"id"`
		Bytes    int64    `json:"bytes"`
		MIME     string   `json:"mime_type"`
		Status   string   `json:"status"`
		Duration *float64 `json:"duration_seconds"`
	}
	kind := "audio/"
	if part.video {
		kind = "video/"
	}
	if resp.StatusCode != http.StatusOK || common.DecodeJsonBody(io.LimitReader(resp.Body, 64*1024), &file) != nil ||
		file.ID != part.fileID || file.Bytes <= 0 || file.Bytes > 512*1024*1024 || !strings.HasPrefix(file.MIME, kind) ||
		file.Status != "active" || file.Duration == nil ||
		*file.Duration <= 0 || math.IsNaN(*file.Duration) || math.IsInf(*file.Duration, 0) {
		return 0, unverified
	}
	return *file.Duration, nil
}
