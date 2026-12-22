package controller

import (
	"errors"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

var billingSettlementLocation = time.FixedZone("Asia/Shanghai", 8*60*60)

type providerBillingDiscountRequest struct {
	EffectiveDate   string          `json:"effective_date"`
	PeriodStart     int64           `json:"period_start"`
	ChannelId       int             `json:"channel_id"`
	Discount        decimal.Decimal `json:"discount"`
	ExpectedVersion int64           `json:"expected_version"`
}

// PutAdminProviderBillingDiscount updates a channel's monthly discount schedule. The
// operator no longer types a reason: the server records the fixed system
// operation description so the audit trail stays complete without frontend
// input. Period, channel, coefficient range, expected-version and admin
// permission checks are unchanged; conflicts still require a refresh.
func PutAdminProviderBillingDiscount(c *gin.Context) {
	var request providerBillingDiscountRequest
	if err := c.ShouldBindJSON(&request); err != nil || !validProviderBillingPeriod(request.PeriodStart) || request.Discount.LessThanOrEqual(decimal.Zero) || request.Discount.GreaterThan(decimal.NewFromInt(1)) || request.ExpectedVersion < 0 {
		common.ApiErrorMsg(c, "invalid provider discount")
		return
	}
	var effectiveFrom int64
	if request.EffectiveDate != "" {
		date, err := time.ParseInLocation(time.DateOnly, request.EffectiveDate, billingSettlementLocation)
		if err != nil {
			common.ApiErrorMsg(c, "invalid discount effective date")
			return
		}
		effectiveFrom = date.Unix()
	}
	discount := model.ProviderChannelBillingDiscount{
		PeriodStart: request.PeriodStart, ChannelId: request.ChannelId,
		Discount: request.Discount, Reason: model.ReasonChannelDiscountManualUpdate,
	}
	if err := model.SaveProviderChannelBillingDiscount(&discount, request.ExpectedVersion, c.GetInt("id"), effectiveFrom); err != nil {
		respondBillingReconciliationWriteError(c, err)
		return
	}
	common.ApiSuccess(c, discount)
}

func validProviderBillingPeriod(periodStart int64) bool {
	if periodStart <= 0 {
		return false
	}
	period := time.Unix(periodStart, 0).In(billingSettlementLocation)
	return periodStart == time.Date(period.Year(), period.Month(), 1, 0, 0, 0, 0, billingSettlementLocation).Unix()
}

func respondBillingReconciliationWriteError(c *gin.Context, err error) {
	if errors.Is(err, model.ErrBillingReconciliationVersionConflict) {
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": err.Error()})
		return
	}
	common.ApiError(c, err)
}
