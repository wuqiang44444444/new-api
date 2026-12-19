package controller

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// Pending channels remain manually disabled until approval.
const filterPendingReview = -2

func ReviewChannels(c *gin.Context) {
	body := bulkBody(c, "ids", "versions", "decision")
	var ids []int
	var versions map[int]string
	var decision string
	if common.Unmarshal(body["ids"], &ids) != nil || common.Unmarshal(body["versions"], &versions) != nil ||
		common.Unmarshal(body["decision"], &decision) != nil || decision != "approve" {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err := model.ApproveChannels(ids, versions, c.GetInt("id"), service.ChannelStatusAuditForRequest(c, nil)); err != nil {
		common.ApiErrorT(c, "Channel review failed. Refresh the list and check the selected channels.")
		return
	}
	recordManageAudit(c, "channel.review", map[string]any{"ids": ids, "decision": decision})
	common.ApiSuccess(c, len(ids))
}
