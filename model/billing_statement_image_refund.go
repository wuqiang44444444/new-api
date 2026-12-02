package model

import (
	"math"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

const (
	StatementImageRefundModeLogKey = "statement_image_refund_mode"
	StatementImagePrechargeLogKey  = "statement_image_precharge"
)

// ImageStatementPrecharge contains only the customer-visible reservation facts.
type ImageStatementPrecharge struct {
	Quota        int      `json:"quota"`
	ImageCount   *int     `json:"image_count,omitempty"`
	UnitPriceUSD *float64 `json:"unit_price_usd,omitempty"`
}

func isImageStatementFullRefund(task *Task, event TaskBillingDelivery, logType int) bool {
	if logType != LogTypeConsume || event.Event != "complete" || event.BeforeQuota <= 0 || event.BeforeQuota > math.MaxInt32 || event.AfterQuota != 0 ||
		!IsImageTask(task) || !task.Status.ShouldRefundOnTerminal() || task.Quota != 0 {
		return false
	}
	async := task.PrivateData.AsyncBilling
	if async == nil || async.State != TaskBillingStateSettled || async.CalculationSource != "refund" ||
		async.QuotaClamp != nil || (async.TargetQuota != nil && *async.TargetQuota != 0) {
		return false
	}
	calculation := async.Calculation
	if calculation == nil || calculation.Version != 1 || calculation.Quota != 0 || len(calculation.Steps) != 1 ||
		(calculation.OriginalQuota != nil && *calculation.OriginalQuota != 0) {
		return false
	}
	step := calculation.Steps[0]
	return step.Op == "refund" && step.Unit == "quota" && step.Result == "0" &&
		len(step.Inputs) == 1 && step.Inputs[0] == strconv.Itoa(event.BeforeQuota)
}

// ImageStatementRefundFacts projects the frozen reservation only for a verified
// full release. The amount can be known even when the meter is unknown.
func ImageStatementRefundFacts(task *Task, event TaskBillingDelivery, logType int) (string, *ImageStatementPrecharge) {
	if !isImageStatementFullRefund(task, event, logType) {
		return "", nil
	}
	precharge := &ImageStatementPrecharge{Quota: event.BeforeQuota}
	billing := task.PrivateData.BillingContext
	if billing == nil || billing.InitialCalculation == nil {
		return BillingReconciliationModeUnknown, precharge
	}
	initial := billing.InitialCalculation
	if initial.Version != 1 || initial.Quota != event.BeforeQuota {
		return BillingReconciliationModeUnknown, precharge
	}
	mode := frozenImageStatementRefundMode(task, precharge)
	if (mode == BillingReconciliationModePerImage || mode == BillingReconciliationModePerCall) &&
		initial.FixedPrice != nil && *initial.FixedPrice > 0 && finiteStatementNumber(*initial.FixedPrice) {
		precharge.UnitPriceUSD = initial.FixedPrice
	}
	return mode, precharge
}

func frozenImageStatementRefundMode(task *Task, precharge *ImageStatementPrecharge) string {
	billing := task.PrivateData.BillingContext
	initial := billing.InitialCalculation
	// Old fixed-price image calculations can carry the priced quantity and
	// price even when they did not serialize the request unit.
	if initial.ImageCount != nil && (initial.BillingUnit == billingexpr.BillingUnitRequest ||
		(initial.BillingUnit == "" && initial.FixedPrice != nil && *initial.FixedPrice > 0 && finiteStatementNumber(*initial.FixedPrice))) {
		if *initial.ImageCount > 0 && *initial.ImageCount <= dto.MaxImageN {
			precharge.ImageCount = initial.ImageCount
			return BillingReconciliationModePerImage
		}
		return BillingReconciliationModeUnknown
	}
	switch initial.BillingUnit {
	case billingexpr.BillingUnitRequest:
		return BillingReconciliationModePerCall
	case billingexpr.BillingUnitToken:
		return BillingReconciliationModeToken
	case "":
		snapshot := billing.TieredSnapshot
		if snapshot == nil {
			snapshot = task.PrivateData.AsyncBilling.TieredSnapshot
		}
		if snapshot != nil {
			switch customerUsageTierMetersForTask(snapshot.ExprString, initial.MatchedTier) {
			case usageFixedImage:
				return BillingReconciliationModePerImage
			case usageFixedCall:
				return BillingReconciliationModePerCall
			case usageTokenTier:
				return BillingReconciliationModeToken
			}
			if initial.MatchedTier == "" && (snapshot.EstimatedBillingUnit == "" || snapshot.EstimatedBillingUnit == billingexpr.BillingUnitToken) &&
				!billingexpr.UsesFixedPricing(snapshot.ExprString) &&
				BillingStatementExpressionMode(snapshot.ExprString, snapshot.UsageUnits) == BillingReconciliationModeToken {
				return BillingReconciliationModeToken
			}
			return BillingReconciliationModeUnknown
		}
		// Non-expression reservations use the frozen price and the validated
		// n multiplier recorded by ModelPriceHelper.
		data := task.PrivateData.ImageTask
		if data == nil || data.Price == nil || data.Price.UsePrice != billing.PerCallBilling {
			return BillingReconciliationModeUnknown
		}
		if !data.Price.UsePrice {
			if billing.ModelRatio > 0 && finiteStatementNumber(billing.ModelRatio) && data.Price.ModelRatio == billing.ModelRatio {
				return BillingReconciliationModeToken
			}
			return BillingReconciliationModeUnknown
		}
		n := billing.OtherRatios["n"]
		if price := billing.ModelPrice; price > 0 && finiteStatementNumber(price) && data.Price.ModelPrice == price &&
			n >= 1 && n <= dto.MaxImageN && n == float64(int(n)) {
			precharge.ImageCount = common.GetPointer(int(n))
			precharge.UnitPriceUSD = &price
			return BillingReconciliationModePerImage
		}
	}
	return BillingReconciliationModeUnknown
}

func (parsed *parsedBillingReconciliationLog) applyImageStatementFullRefund(mode string, precharge *ImageStatementPrecharge) {
	switch mode {
	case BillingReconciliationModePerImage, BillingReconciliationModePerCall,
		BillingReconciliationModeToken, BillingReconciliationModeUnknown:
		parsed.imageTaskFullyRefunded = true
		if precharge != nil && precharge.Quota > 0 && precharge.Quota <= math.MaxInt32 &&
			(precharge.ImageCount == nil || (mode == BillingReconciliationModePerImage && *precharge.ImageCount > 0 && *precharge.ImageCount <= dto.MaxImageN)) &&
			(precharge.UnitPriceUSD == nil || ((mode == BillingReconciliationModePerImage || mode == BillingReconciliationModePerCall) &&
				*precharge.UnitPriceUSD > 0 && finiteStatementNumber(*precharge.UnitPriceUSD))) {
			parsed.imagePrecharge = precharge
		}
		parsed.billingMode = mode
		parsed.billableImageApplicable = mode == BillingReconciliationModePerImage
		parsed.billableImageCount = nil
		if parsed.billableImageApplicable {
			parsed.billableImageCount = common.GetPointer(int64(0))
		}
	}
}

func (parsed *parsedBillingReconciliationLog) rejectImageStatementFullRefund() {
	parsed.recordedOriginalQuota = nil
	parsed.imageRefundEvidenceConflict = true
	parsed.unavailable = true
	parsed.originalReplayReason = BillingOriginalReplayUnverified
}
