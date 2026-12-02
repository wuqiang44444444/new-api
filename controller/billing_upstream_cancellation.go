package controller

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func GetAdminUpstreamCancellations(c *gin.Context) {
	reviewAdminUpstreamCancellations(c, false)
}

func PostAdminUpstreamCancellationSync(c *gin.Context) {
	reviewAdminUpstreamCancellations(c, true)
}

func reviewAdminUpstreamCancellations(c *gin.Context, syncUsage bool) {
	period, ok := parseBillingReconciliationPeriod(c)
	if !ok {
		return
	}
	channel := parsePositiveQueryId(c, "channel_id")
	if channel <= 0 {
		if channel == 0 {
			common.ApiErrorMsg(c, i18n.T(c, i18n.MsgDistributorInvalidChannelId))
		}
		return
	}
	version, urlKey := c.Query("report_version"), c.Query("url_key")
	if !model.DailyReportSourceSupported() {
		common.ApiErrorMsg(c, "Billing report source is unsupported")
		return
	}
	if len(version) > 1024 {
		common.ApiErrorMsg(c, "Invalid billing report version")
		return
	}
	if !validateUpstreamReportURL(c, urlKey) {
		return
	}
	timeout := 10 * time.Second
	if syncUsage {
		timeout = 50 * time.Second
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), timeout)
	defer cancel()
	if version != "" {
		var err error
		ctx, _, err = model.ResolveBillingReport(ctx, period.StartTimestamp, period.EndTimestamp, version)
		if err != nil {
			common.ApiError(c, err)
			return
		}
	}
	filter := model.UpstreamBillingDetailFilter{
		Start: period.StartTimestamp, End: period.EndTimestamp, ChannelIds: []int{channel}, URLKey: urlKey,
	}
	result, err := service.ReviewUpstreamCancellations(ctx, filter, c.GetInt("id"), syncUsage)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, result)
}
