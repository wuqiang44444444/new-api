package model

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"golang.org/x/net/http/httpguts"
)

var responseUsageFilterPath = regexp.MustCompile(`^usage(?:\.[A-Za-z_][A-Za-z0-9_-]*)+$`)

// NormalizeResponseFilters validates and normalizes the submitted filter lists
// while preserving unrelated settings.
func (channel *Channel) NormalizeResponseFilters(setting dto.ChannelSettings) error {
	var settings map[string]json.RawMessage
	for _, field := range []struct {
		key     string
		rules   []string
		valid   func(string) bool
		message string
	}{
		{"upstream_response_header_filters", setting.UpstreamResponseHeaderFilters, validUpstreamResponseHeaderFilter, "Use a header name or a prefix ending in * on each line"},
		{"response_usage_filters", setting.ResponseUsageFilters, responseUsageFilterPath.MatchString, "Use an exact usage field path on each line, such as usage.cost"},
	} {
		if len(field.rules) == 0 {
			continue
		}
		normalized := make([]string, 0, len(field.rules))
		for _, rule := range field.rules {
			rule = strings.TrimSpace(rule)
			if rule == "" {
				continue
			}
			if !field.valid(rule) {
				return common.NewMessage(field.message)
			}
			normalized = append(normalized, rule)
		}
		if slices.Equal(field.rules, normalized) {
			continue
		}
		if settings == nil {
			if err := common.UnmarshalJsonStr(*channel.Setting, &settings); err != nil {
				return err
			}
		}
		encoded, err := common.Marshal(normalized)
		if err != nil {
			return err
		}
		settings[field.key] = encoded
	}
	if settings == nil {
		return nil
	}
	updated, err := common.Marshal(settings)
	if err != nil {
		return err
	}
	channel.Setting = common.GetPointer[string](string(updated))
	return nil
}

func validUpstreamResponseHeaderFilter(rule string) bool {
	name := strings.TrimSuffix(rule, "*")
	return httpguts.ValidHeaderFieldName(name) && !strings.Contains(name, "*")
}
