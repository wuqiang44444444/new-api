package service

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/gin-gonic/gin"
)

func filterChannelUpstreamResponseHeader(c *gin.Context, name string, values []string) []string {
	if c == nil || len(values) == 0 {
		return values
	}
	setting, _ := common.GetContextKeyType[dto.ChannelSettings](c, constant.ContextKeyChannelSetting)
	rules := setting.UpstreamResponseHeaderFilters
	if len(rules) == 0 {
		return values
	}
	if matchesUpstreamResponseHeaderFilter(name, rules) {
		return nil
	}
	if !strings.EqualFold(name, "Access-Control-Expose-Headers") {
		return values
	}

	var remaining []string
	removed := false
	for _, value := range values {
		for field := range strings.SplitSeq(value, ",") {
			field = strings.TrimSpace(field)
			if field == "" {
				continue
			}
			if matchesUpstreamResponseHeaderFilter(field, rules) {
				removed = true
			} else {
				remaining = append(remaining, field)
			}
		}
	}
	if !removed {
		return values
	}
	if len(remaining) == 0 {
		return nil
	}
	return []string{strings.Join(remaining, ", ")}
}

func matchesUpstreamResponseHeaderFilter(name string, rules []string) bool {
	for _, rule := range rules {
		prefix, wildcard := strings.CutSuffix(rule, "*")
		if wildcard {
			if prefix != "" && len(name) >= len(prefix) && strings.EqualFold(name[:len(prefix)], prefix) {
				return true
			}
		} else if strings.EqualFold(name, rule) {
			return true
		}
	}
	return false
}
