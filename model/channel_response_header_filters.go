package model

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"golang.org/x/net/http/httpguts"
)

// NormalizeUpstreamResponseHeaderFilters validates the submitted channel rules
// and saves the trimmed rules without rewriting unrelated settings.
func (channel *Channel) NormalizeUpstreamResponseHeaderFilters(rules []string) error {
	if len(rules) == 0 {
		return nil
	}
	normalized := make([]string, 0, len(rules))
	for _, rule := range rules {
		rule = strings.TrimSpace(rule)
		if rule == "" {
			continue
		}
		name := strings.TrimSuffix(rule, "*")
		if !httpguts.ValidHeaderFieldName(name) || strings.Contains(name, "*") {
			return common.NewMessage("Use a header name or a prefix ending in * on each line")
		}
		normalized = append(normalized, rule)
	}
	if slices.Equal(rules, normalized) {
		return nil
	}

	var settings map[string]json.RawMessage
	if err := common.UnmarshalJsonStr(*channel.Setting, &settings); err != nil {
		return err
	}
	encoded, err := common.Marshal(normalized)
	if err != nil {
		return err
	}
	settings["upstream_response_header_filters"] = encoded
	updated, err := common.Marshal(settings)
	if err != nil {
		return err
	}
	channel.Setting = common.GetPointer[string](string(updated))
	return nil
}
