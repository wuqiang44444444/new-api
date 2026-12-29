package controller

import (
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

// Only single-credential channels using the standard form contract. In particular,
// typed channels and plugin credentials must go through their dedicated editors.
func bulkChannelType(t int) bool {
	switch t {
	case constant.ChannelTypeOpenAI, constant.ChannelTypeAzure, constant.ChannelTypeAnthropic,
		constant.ChannelTypeGemini, constant.ChannelTypeDeepSeek, constant.ChannelTypeOpenRouter,
		constant.ChannelTypeAli, constant.ChannelTypeMoonshot, constant.ChannelTypeMistral,
		constant.ChannelTypeNewAPI, constant.ChannelTypeSiliconFlow, constant.ChannelTypeXai,
		constant.ChannelTypeZhipu_v4, constant.ChannelTypeCohere, constant.ChannelTypePerplexity:
		return true
	}
	return false
}

func bulkList(raw string, models bool) (string, bool) {
	seen := map[string]bool{}
	var list []string
	for _, name := range strings.Split(raw, ",") {
		name = strings.TrimSpace(name)
		if name == "" || len(name) > 255 || strings.ContainsAny(name, "\r\n\x00") || !models && !ratio_setting.ContainsGroupRatio(name) {
			return "", false
		}
		if !seen[name] {
			list = append(list, name)
			seen[name] = true
		}
	}
	return strings.Join(list, ","), len(list) > 0 && len(list) <= 2000
}

func bulkJSON(raw string) (map[string]common.RawMessage, error) {
	fields := map[string]common.RawMessage{}
	if raw != "" {
		if err := common.UnmarshalJsonStr(raw, &fields); err != nil || fields == nil {
			return nil, model.ErrStaleChannelBulk
		}
		// Reordering case aliases can change which value the typed decoder sees.
		seen := make(map[string]bool, len(fields))
		for key := range fields {
			folded := strings.ToLower(key)
			if seen[folded] {
				return nil, model.ErrStaleChannelBulk
			}
			seen[folded] = true
		}
	}
	return fields, nil
}

func bulkText(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func bulkValidMapping(c *model.Channel) bool {
	if c.GetModelMapping() == "" {
		return true
	}
	var pairs map[string]string
	if common.UnmarshalJsonStr(c.GetModelMapping(), &pairs) != nil || pairs == nil || len(pairs) > 2000 {
		return false
	}
	for k, v := range pairs {
		if strings.TrimSpace(k) == "" || strings.TrimSpace(v) == "" || len(k) > 255 || len(v) > 255 {
			return false
		}
		if _, _, err := model.ResolveModelMapping(k, pairs); err != nil {
			return false
		}
	}
	return true
}

func validBulkStatusCodes(value string) bool {
	var codes map[string]common.RawMessage
	if utf8.RuneCountInString(value) > 1024 || common.UnmarshalJsonStr(value, &codes) != nil || codes == nil {
		return false
	}
	for from, to := range codes {
		a, e := strconv.Atoi(from)
		b, e2 := strconv.Atoi(strings.Trim(string(to), "\""))
		if e != nil || e2 != nil || a < 100 || b < 100 || a > 599 || b > 599 {
			return false
		}
	}
	return true
}

// Validate before calling any Channel getter which can repair malformed JSON on read.
func mergeBulkFields(change *model.ChannelBulkChange, fields map[string]common.RawMessage, discover bool) string {
	c := &change.After
	setting, err := bulkJSON(bulkText(c.Setting))
	if err != nil {
		return "setting"
	}
	other, err := bulkJSON(c.OtherSettings)
	if err != nil {
		return "settings"
	}
	if !bulkChannelType(c.Type) || c.ChannelInfo.IsMultiKey {
		return "type"
	}
	for _, field := range slices.Sorted(maps.Keys(fields)) {
		raw := fields[field]
		if len(raw) == 0 || string(raw) == "null" {
			return "format"
		}
		col := field
		var value string
		switch field {
		case "models", "groups":
			var names []string
			if common.Unmarshal(raw, &names) != nil || len(names) == 0 {
				return field
			}
			for _, name := range names {
				if strings.Contains(name, ",") {
					return field
				}
			}
			value = strings.Join(names, ",")
		case "model_mapping", "status_code_mapping":
			if raw[0] != '{' {
				return field
			}
			value = string(raw)
		case "enabled", "auto_ban":
			var v bool
			if common.Unmarshal(raw, &v) != nil {
				return field
			}
			value = "0"
			if v {
				value = "1"
			}
		case "weight", "priority", "tpm_limit", "http2_connection_shards":
			value = string(raw)
		default:
			if common.Unmarshal(raw, &value) != nil {
				return "format"
			}
			value = strings.TrimSpace(value)
		}
		if strings.ContainsRune(value, 0) || utf8.RuneCountInString(value) > 32767 {
			return "format"
		}
		if value == "" && !slices.Contains([]string{"tag", "remark", "openai_organization", "test_model", "azure_responses_version"}, field) {
			return "format"
		}
		switch field {
		case "name":
			c.Name = value
		case "key":
			if strings.ContainsAny(value, "\r\n") || strings.HasPrefix(value, "[") || service.CheckSubmittedPluginCredentials(c.Type, "", value, "") != nil {
				return field
			}
			c.Key = value
		case "base_url":
			u, e := url.Parse(value)
			if e != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
				return field
			}
			clean := strings.TrimRight(value, "/")
			c.BaseURL = &clean
		case "http_protocol":
			if value != "auto" && value != "http1" {
				return field
			}
			setting[field], _ = common.Marshal(value)
			col = "setting"
		case "http2_connection_shards":
			n, e := strconv.Atoi(value)
			if e != nil || n < 1 || n > 8 {
				return field
			}
			setting[field], _ = common.Marshal(n)
			col = "setting"
		case "other":
			if c.Type != constant.ChannelTypeAzure || strings.ContainsAny(value, "\r\n?#&") {
				return field
			}
			c.Other = value
		case "azure_responses_version":
			if c.Type != constant.ChannelTypeAzure || strings.ContainsAny(value, "\r\n?#&") {
				return field
			}
			other[field], _ = common.Marshal(value)
			col = "settings"
		case "models":
			names, ok := bulkList(value, true)
			if !ok {
				return field
			}
			c.Models = names
		case "groups":
			col = "group"
			groups, ok := bulkList(value, false)
			if !ok || model.ValidateChannelGroupLength(groups) != nil {
				return field
			}
			c.Group = groups
		case "tag":
			c.Tag = &value
		case "remark":
			if utf8.RuneCountInString(value) > 255 {
				return field
			}
			c.Remark = &value
		case "openai_organization":
			if c.Type != constant.ChannelTypeOpenAI {
				return field
			}
			c.OpenAIOrganization = &value
			col = "OpenAIOrganization"
		case "test_model":
			c.TestModel = &value
		case "priority":
			n, e := strconv.ParseInt(value, 10, 32)
			if e != nil {
				return field
			}
			c.Priority = &n
		case "tpm_limit":
			var limit int64
			if common.Unmarshal(raw, &limit) != nil || limit < 0 || limit > model.MaxChannelTPM {
				return field
			}
			c.TPMLimit = &limit
		case "weight":
			n, e := strconv.ParseUint(value, 10, 31)
			if e != nil {
				return field
			}
			w := uint(n)
			c.Weight = &w
		case "auto_ban":
			if value != "0" && value != "1" {
				return field
			}
			n, _ := strconv.Atoi(value)
			c.AutoBan = &n
		case "enabled":
			if change.Before != nil {
				return field
			}
			// Validate the input boolean, but only an explicit review can enable a new channel.
			continue
		case "model_mapping":
			c.ModelMapping = &value
			if !bulkValidMapping(c) {
				return field
			}
		case "status_code_mapping":
			if !validBulkStatusCodes(value) {
				return field
			}
			c.StatusCodeMapping = common.GetPointer(bulkOverrideText(raw))
		default:
			return "format"
		}
		if !slices.Contains(change.Columns, col) {
			change.Columns = append(change.Columns, col)
		}
	}
	if slices.Contains(change.Columns, "setting") {
		buf, err := common.Marshal(setting)
		if err != nil {
			return "setting"
		}
		s := string(buf)
		c.Setting = &s
	}
	if slices.Contains(change.Columns, "settings") {
		buf, err := common.Marshal(other)
		if err != nil {
			return "settings"
		}
		c.OtherSettings = string(buf)
	}
	if change.Before != nil && c.GetBaseURL() != change.Before.GetBaseURL() {
		// Automatic discovery merges models after the submitted key was validated.
		if !slices.Contains(change.Columns, "key") {
			return "key"
		}
		if bulkText(c.HeaderOverride) != "" || bulkText(c.ParamOverride) != "" {
			return "base_url"
		}
	}
	if c.Name == "" {
		return "name"
	}
	if strings.TrimSpace(c.Key) == "" {
		return "key"
	}
	if c.Type == constant.ChannelTypeAzure || c.Type == constant.ChannelTypeNewAPI {
		if strings.TrimSpace(bulkText(c.BaseURL)) == "" {
			return "base_url"
		}
	}
	if c.Type == constant.ChannelTypeAzure && strings.TrimSpace(c.Other) == "" {
		return "other"
	}
	if change.Before == nil && c.BaseURL == nil {
		c.BaseURL = common.GetPointer("")
	}
	if !discover && c.Models == "" {
		return "models"
	}
	if !discover && len(c.GetModels())*len(c.GetGroups()) > 10000 {
		return "models"
	}
	if err := validateChannel(c, change.Before == nil); err != nil {
		return "setting"
	}
	if !discover && model.ValidateSeedanceChannelModelUniqueness(nil, c) != nil {
		return "models"
	}
	return ""
}
