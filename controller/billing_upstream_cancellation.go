package controller

import (
	"context"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func GetAdminUpstreamCancellations(c *gin.Context) {
	reviewAdminUpstreamCancellations(c, false, false)
}

func PostAdminUpstreamCancellationSync(c *gin.Context) {
	reviewAdminUpstreamCancellations(c, true, false)
}

func PostRootUpstreamCancellationBindings(c *gin.Context) {
	reviewAdminUpstreamCancellations(c, false, true)
}

func reviewAdminUpstreamCancellations(c *gin.Context, syncUsage, bindHistorical bool) {
	if (syncUsage || bindHistorical) && model.BillingStatementsPaused() {
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, model.ErrBillingStatementMaintenanceActive)
		return
	}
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
	if bindHistorical && (version == "" || version == "-") {
		common.ApiErrorT(c, "A report version is required for upstream queries filtered by URL")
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
	if bindHistorical {
		var input service.HistoricalUpstreamUsageBindingRequest
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 256<<10)
		if err := common.DecodeJson(c.Request.Body, &input); err != nil {
			common.ApiErrorT(c, "Invalid historical upstream usage mapping")
			return
		}
		added, err := service.BindHistoricalUpstreamUsage(ctx, filter, c.GetInt("id"), input)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		common.ApiSuccess(c, gin.H{"bound": added})
		return
	}
	receiptPage := parsePositiveQueryId(c, "receipt_page")
	if receiptPage < 0 {
		return
	}
	result, err := service.ReviewUpstreamCancellations(ctx, filter, c.GetInt("id"), syncUsage, receiptPage)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, result)
}
