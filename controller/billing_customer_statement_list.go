package controller

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
)

func GetAdminCustomerBillingStatements(c *gin.Context) {
	period, ok := parseBillingReconciliationPeriod(c)
	if !ok {
		return
	}

	page, err := strconv.Atoi(c.DefaultQuery("page", "1"))
	if err != nil || page <= 0 {
		common.ApiErrorMsg(c, "invalid page")
		return
	}
	pageSize, err := strconv.Atoi(c.DefaultQuery("page_size", "20"))
	if err != nil || (pageSize != 10 && pageSize != 20 && pageSize != 50 && pageSize != 100) {
		common.ApiErrorMsg(c, "invalid page_size")
		return
	}

	search := strings.TrimSpace(c.Query("search"))
	if len(search) > 100 {
		common.ApiErrorMsg(c, "invalid search")
		return
	}
	qualityStatus := strings.TrimSpace(c.Query("quality_status"))
	if qualityStatus != "" && qualityStatus != "complete" && qualityStatus != "partial" {
		common.ApiErrorMsg(c, "invalid quality_status")
		return
	}
	sortBy := strings.TrimSpace(c.DefaultQuery("sort_by", "net_quota"))
	if sortBy != "net_quota" && sortBy != "requests" && sortBy != "original_quota" && sortBy != "username" {
		common.ApiErrorMsg(c, "invalid sort_by")
		return
	}
	sortOrder := strings.TrimSpace(c.DefaultQuery("sort_order", "desc"))
	if sortOrder != "asc" && sortOrder != "desc" {
		common.ApiErrorMsg(c, "invalid sort_order")
		return
	}

	cancelReport, ok := bindBillingReport(c, period)
	if !ok {
		return
	}
	defer cancelReport()
	versions, err := model.CurrentBillingStatementListItems(c.Request.Context(), period.StartTimestamp, period.EndTimestamp)
	if err != nil {
		respondBillingStatementVersionError(c, err)
		return
	}
	result, err := model.GetBillingCustomerStatementList(c.Request.Context(),
		period.StartTimestamp,
		period.EndTimestamp,
		search,
		qualityStatus,
		sortBy,
		sortOrder,
		page,
		pageSize,
		versions...,
	)
	if err != nil {
		respondBillingStatementVersionError(c, err)
		return
	}
	model.BillingReportFromContext(c.Request.Context()).IncludeIncompleteDates()
	respondBillingReconciliation(c, period, gin.H{
		"search": search, "quality_status": qualityStatus,
		"sort_by": sortBy, "sort_order": sortOrder,
		"page": page, "page_size": pageSize,
		"billing_version_amounts": "confirmed_customers_use_confirmed_versions",
	}, result, "main_database+log_database")
}

func GetAdminIncompleteBillingDay(c *gin.Context) {
	period, ok := parseBillingReconciliationPeriod(c)
	if !ok {
		return
	}
	date, err := time.ParseInLocation(time.DateOnly, c.Query("date"), model.UsageAnalyticsZone())
	if err != nil || date.Unix() < period.StartTimestamp || date.Unix() > period.EndTimestamp {
		common.ApiErrorMsg(c, "Invalid time range")
		return
	}
	page, err := strconv.Atoi(c.DefaultQuery("page", "1"))
	if err != nil || page < 1 {
		common.ApiErrorMsg(c, "invalid page")
		return
	}
	if c.Query("report_version") == "" {
		common.ApiErrorMsg(c, "Invalid billing report version")
		return
	}
	cancel, ok := bindBillingReport(c, period)
	if !ok {
		return
	}
	defer cancel()
	result, err := model.GetIncompleteBillingDay(c.Request.Context(), date.Unix(), page)
	if errors.Is(err, model.ErrBillingReportChanged) {
		common.ApiError(c, err)
		return
	}
	if err != nil {
		respondBillingStatementVersionError(c, err)
		return
	}
	common.ApiSuccess(c, result)
}
