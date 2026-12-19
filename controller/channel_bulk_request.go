package controller

import (
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"golang.org/x/net/http/httpguts"
)

// Match the single-channel editor: clearing a JSON field stores an empty
// string, so it no longer counts as a configured override.
func bulkOverrideText(raw common.RawMessage) string {
	if len(raw) >= 2 && raw[0] == '{' && raw[len(raw)-1] == '}' && strings.TrimSpace(string(raw[1:len(raw)-1])) == "" {
		return ""
	}
	return string(raw)
}

// Consume only the request and response fields. On edits, merge into each
// channel's own settings, including fields unknown to this server version.
func bulkRequestSettings(ctx *gin.Context, change *model.ChannelBulkChange, item bulkItem) string {
	ch := &change.After
	setting, err := bulkJSON(bulkText(ch.Setting))
	if err != nil {
		return "setting"
	}
	other, err := bulkJSON(ch.OtherSettings)
	if err != nil {
		return "settings"
	}
	shared := ch.Type == constant.ChannelTypeNewAPI || ch.Type == constant.ChannelTypeAdvancedCustom ||
		ch.Type == constant.ChannelTypeSub2API || ch.Type == constant.ChannelTypeVLLM || ch.Type == constant.ChannelTypeSGLang
	openAI := shared || ch.Type == constant.ChannelTypeOpenAI || ch.Type == constant.ChannelTypeCodex
	claude := shared || ch.Type == constant.ChannelTypeAnthropic
	websocket := ch.Type == constant.ChannelTypeAzure || (openAI && ch.Type != constant.ChannelTypeVLLM && ch.Type != constant.ChannelTypeSGLang)
	if ch.Type == constant.ChannelTypeTaskPlugin {
		var config dto.ChannelSettings
		if common.UnmarshalJsonStr(bulkText(ch.Setting), &config) != nil {
			return "setting"
		}
		plugin, ok := jsplugin.DefaultRegistry.Get(strings.TrimSpace(config.TaskPluginKey))
		if !ok {
			return "type"
		}
		openAI = plugin.Meta.HasProviderPart()
		claude = openAI
		websocket = plugin.Meta.ServesResponsesWebSocket("")
	}
	for _, field := range slices.Sorted(maps.Keys(item)) {
		raw := item[field]
		column := "setting"
		boolean := true
		switch field {
		case "param_override", "header_override":
			boolean = false
			column = field
			if len(raw) == 0 || raw[0] != '{' {
				return field
			}
			if field == "header_override" {
				if !validBulkHeaderOverride(raw) {
					return field
				}
				ch.HeaderOverride = common.GetPointer(bulkOverrideText(raw))
			} else {
				if !validBatchHeaderOperations(raw) {
					return field
				}
				ch.ParamOverride = common.GetPointer(bulkOverrideText(raw))
			}
		case "request_plugins", "upstream_response_header_filters", "response_usage_filters":
			boolean = false
			var entries []string
			if common.Unmarshal(raw, &entries) != nil || entries == nil || slices.Contains(entries, "") {
				return field
			}
			if field == "request_plugins" && (change.Before != nil || len(entries) > 0) && !bulkPermission(ctx, authz.TaskPluginBind) {
				return "permission"
			}
		case "system_prompt":
			boolean = false
			if len(raw) == 0 || raw[0] != '"' {
				return field
			}
		case "force_format":
			if ch.Type != constant.ChannelTypeOpenAI {
				return field
			}
		case "responses_websocket_enabled":
			if !websocket {
				return field
			}
		case "thinking_to_content", "pass_through_body_enabled", "system_prompt_override":
		case "ollama_openai_chat":
			if ch.Type != constant.ChannelTypeOllama {
				return field
			}
			column = "settings"
		case "allow_service_tier", "allow_inference_geo":
			if !openAI && !claude {
				return field
			}
			column = "settings"
		case "disable_store", "allow_safety_identifier", "allow_include_obfuscation":
			if !openAI {
				return field
			}
			column = "settings"
		case "allow_speed":
			if !claude {
				return field
			}
			column = "settings"
		case "claude_beta_query":
			if ch.Type != constant.ChannelTypeAnthropic {
				return field
			}
			column = "settings"
		default:
			continue
		}
		if column == "setting" || column == "settings" {
			if boolean && string(raw) != "true" && string(raw) != "false" {
				return field
			}
			values := setting
			if column == "settings" {
				values = other
			}
			for k := range values {
				if strings.EqualFold(k, field) {
					delete(values, k)
				}
			}
			values[field] = raw
		}
		if !slices.Contains(change.Columns, column) {
			change.Columns = append(change.Columns, column)
		}
		delete(item, field)
	}
	if slices.Contains(change.Columns, "setting") {
		data, err := common.Marshal(setting)
		if err != nil {
			return "setting"
		}
		ch.Setting = common.GetPointer(string(data))
	}
	if slices.Contains(change.Columns, "settings") {
		data, err := common.Marshal(other)
		if err != nil {
			return "settings"
		}
		ch.OtherSettings = string(data)
	}
	return ""
}

func bulkCredentialHeader(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "authorization", "proxy-authorization", "x-api-key", "api-key", "x-goog-api-key", "cookie":
		return true
	}
	return false
}

func validBulkHeaderOverride(raw common.RawMessage) bool {
	var headers bulkItem
	if common.Unmarshal(raw, &headers) != nil {
		return false
	}
	for name, value := range headers {
		if relaychannel.IsHeaderPassthroughRuleKey(name) {
			// The relay enables passthrough by the presence of the rule.
			if string(value) != "true" {
				return false
			}
			if name != "*" {
				_, pattern, _ := strings.Cut(strings.ToLower(name), ":")
				pattern = strings.TrimSpace(pattern)
				if _, err := regexp.Compile(pattern); err != nil || pattern == "" {
					return false
				}
			}
			continue
		}
		var text string
		if !httpguts.ValidHeaderFieldName(name) || string(value) == "null" || common.Unmarshal(value, &text) != nil || !httpguts.ValidHeaderFieldValue(text) {
			return false
		}
		// Overrides are readable channel configuration. Reference the channel
		// key instead of embedding a second credential in a header.
		text = strings.TrimSpace(text)
		if bulkCredentialHeader(name) && text != "" && text != "{api_key}" {
			scheme, key, _ := strings.Cut(text, " ")
			if !httpguts.ValidHeaderFieldName(scheme) || key != "{api_key}" {
				return false
			}
		}
		if source, ok := strings.CutPrefix(text, "{client_header:"); ok {
			source, ok = strings.CutSuffix(source, "}")
			if !ok || !httpguts.ValidHeaderFieldName(source) || bulkCredentialHeader(source) {
				return false
			}
		}
	}
	return true
}
