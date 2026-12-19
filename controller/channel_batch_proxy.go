package controller

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
)

// BatchSetChannelProxy backs the selection toolbar. An empty value or a
// missing field must never be interpreted as permission to clear a proxy.
func BatchSetChannelProxy(c *gin.Context) {
	if !bulkPermission(c, authz.ChannelRead) || !bulkPermission(c, authz.ChannelWrite) {
		bulkFailure(c, "permission")
		return
	}
	body := bulkBody(c, "ids", "proxy", "clear")
	var ids []int
	if common.Unmarshal(body["ids"], &ids) != nil || len(ids) == 0 || len(ids) > 1000 {
		bulkFailure(c, "ids")
		return
	}
	var proxy string
	var clear bool
	if body["clear"] != nil {
		if body["proxy"] != nil || common.Unmarshal(body["clear"], &clear) != nil || !clear {
			bulkFailure(c, "proxy")
			return
		}
	} else {
		if common.Unmarshal(body["proxy"], &proxy) != nil {
			bulkFailure(c, "proxy")
			return
		}
		proxy = strings.TrimSpace(proxy)
		if proxy == "" || len(proxy) > 4096 || service.ValidateProxyURL(proxy) != nil {
			bulkFailure(c, "proxy")
			return
		}
	}
	encoded, err := common.Marshal(proxy)
	if err != nil {
		bulkFailure(c, "proxy")
		return
	}
	changes := make([]model.ChannelBulkChange, 0, len(ids))
	previous := map[string]bool{}
	seen := map[int]bool{}
	for _, id := range ids {
		if id <= 0 || seen[id] {
			bulkFailure(c, "ids")
			return
		}
		seen[id] = true
		ch, err := model.GetChannelById(id, true)
		if err != nil {
			bulkFailure(c, "ids")
			return
		}
		if ch.Type == constant.ChannelTypeTaskPlugin && !bulkPermission(c, authz.TaskPluginBind) {
			bulkFailure(c, "permission")
			return
		}
		settings, err := bulkJSON(bulkText(ch.Setting))
		if err != nil {
			bulkFailure(c, "setting")
			return
		}
		// Keep extension fields unknown to this version of ChannelSettings.
		for key, value := range settings {
			if strings.EqualFold(key, "proxy") {
				var old string
				if common.Unmarshal(value, &old) != nil {
					bulkFailure(c, "setting")
					return
				}
				if old != "" && old != proxy {
					previous[old] = true
				}
				delete(settings, key)
			}
		}
		settings["proxy"] = encoded
		data, err := common.Marshal(settings)
		var typed dto.ChannelSettings
		if err != nil || common.Unmarshal(data, &typed) != nil || typed.ValidateHTTPTransport() != nil {
			bulkFailure(c, "setting")
			return
		}
		next := *ch
		next.Setting = common.GetPointer(string(data))
		changes = append(changes, model.ChannelBulkChange{Before: ch, After: next, Columns: []string{"setting"}})
	}
	if err := model.ApplyChannelBulk(changes, "", 0, c.GetInt("id"), model.ChannelStatusAudit{}); err != nil {
		bulkFailure(c, "commit")
		return
	}
	for old := range previous {
		service.InvalidateProxyClient(old)
	}
	recordManageAudit(c, "channel.batch.proxy", map[string]any{"ids": ids, "clear": clear})
	c.JSON(http.StatusOK, gin.H{"success": true, "count": len(ids)})
}
