package common

import (
	"bytes"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
)

// FilterSSEUsage keeps the original string when no configured field was removed.
func FilterSSEUsage(c *gin.Context, data string, usagePaths ...string) string {
	filtered := FilterResponseUsage(c, StringToByteSlice(data), usagePaths...)
	if len(filtered) == len(data) {
		return data
	}
	return string(filtered)
}

// FilterResponseUsage removes exact configured paths from the client payload.
// usagePaths locates the protocol's usage objects in this response or SSE event.
// The upstream payload used for billing is never modified in place.
func FilterResponseUsage(c *gin.Context, data []byte, usagePaths ...string) []byte {
	if c == nil {
		return data
	}
	setting, _ := GetContextKeyType[dto.ChannelSettings](c, constant.ContextKeyChannelSetting)
	if len(setting.ResponseUsageFilters) == 0 {
		return data
	}
	if !bytes.HasPrefix(bytes.TrimSpace(data), []byte("{")) {
		return data
	}

	for _, usagePath := range usagePaths {
		if !ojson.GetBytesNoCopy(data, usagePath).IsObject() {
			continue
		}
		for _, rule := range setting.ResponseUsageFilters {
			// Saved paths are literal object paths rooted at usage.
			path := usagePath + strings.TrimPrefix(rule, "usage")
			filtered, err := ojson.DeleteBytes(data, path)
			if err == nil {
				data = filtered
			}
		}
	}
	return data
}
