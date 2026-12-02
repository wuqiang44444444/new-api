package model

import (
	"github.com/shopspring/decimal"
)

// A report stores the unrounded accumulators so week assembly uses the same
// amount and discount finalizers as the ordinary day/week calculator.
type usageReportMetrics struct {
	VerifiedOriginalBasis bool
	Metrics               UsageAnalyticsMetrics
	Seconds               decimal.Decimal
	SecondsKnown          bool
	Original              decimal.Decimal
	OriginalKnown         bool
	OriginalIncomplete    bool
	Reference             decimal.Decimal
	Coefficients          map[string]struct{}
	Discounts             []usageReportDiscount
}

type usageReportDiscount struct {
	Combination BillingDiscountCombination
	Original    decimal.Decimal
	Complete    bool
}

func makeUsageReportMetrics(a *usageMetricsAcc) usageReportMetrics {
	record := usageReportMetrics{
		VerifiedOriginalBasis: true,
		Metrics:               a.m, Seconds: a.seconds, SecondsKnown: a.secondsKnown, Original: a.original,
		OriginalKnown: a.originalKnown, OriginalIncomplete: a.originalIncomplete,
		Reference: a.reference, Coefficients: a.coefficients,
	}
	if a.discounts != nil {
		for _, entry := range a.discounts.combinations {
			record.Discounts = append(record.Discounts, usageReportDiscount{entry.combo, entry.originalQuota, entry.originalComplete})
		}
		if entry := a.discounts.overflow; entry != nil {
			record.Discounts = append(record.Discounts, usageReportDiscount{entry.combo, entry.originalQuota, entry.originalComplete})
		}
	}
	return record
}

func (r usageReportMetrics) accumulator() *usageMetricsAcc {
	acc := &usageMetricsAcc{
		m: r.Metrics, seconds: r.Seconds, secondsKnown: r.SecondsKnown, original: r.Original,
		originalKnown: r.OriginalKnown, originalIncomplete: r.OriginalIncomplete,
		reference: r.Reference, coefficients: r.Coefficients,
	}
	if !r.VerifiedOriginalBasis && (r.OriginalKnown || r.Metrics.GrossQuota != 0 || r.Metrics.RefundQuota != 0 || r.Metrics.SuccessCalls > r.Metrics.UsageOnlyRows) {
		acc.original, acc.reference = decimal.Zero, decimal.Zero
		acc.originalKnown, acc.originalIncomplete = false, true
		acc.m.EstimateReasons = mergeBillingEstimateReasons(acc.m.EstimateReasons, billingOriginalQuotaNotRecorded)
	}
	if len(r.Discounts) == 0 {
		return acc
	}
	acc.discounts = newBillingDiscountCombinationAccumulator()
	for _, row := range r.Discounts {
		c := row.Combination
		if !r.VerifiedOriginalBasis && !c.Other {
			row.Original, row.Complete = decimal.Zero, false
			c.EstimateReasons = mergeBillingEstimateReasons(c.EstimateReasons, billingOriginalQuotaNotRecorded)
		}
		entry := &billingDiscountCombinationEntry{combo: c, originalQuota: row.Original, originalComplete: row.Complete}
		if c.Other {
			acc.discounts.overflow = entry
			continue
		}
		key := billingDiscountKeyFromProjection(c)
		acc.discounts.combinations[key] = entry
	}
	return acc
}

// Older summaries do not identify which part of the image-output subtotal
// came from the mislabelled input counter. Keep verifiable non-media totals.
func (r usageReportMetrics) publishedAccumulator(head usageReportDay) *usageMetricsAcc {
	acc := r.accumulator()
	if head.MeterVersion >= imageEvidenceUsageMeterVersion && head.HistoricalSource != "" &&
		head.HistoricalMeterVersion < imageEvidenceUsageMeterVersion {
		if _, exists := acc.m.TokenDetails["image_output"]; exists {
			delete(acc.m.TokenDetails, "image_output")
			acc.m.HistoricalImageCoverageUnknown = true
		}
		if acc.m.ImageCountKnown || acc.m.ImageCountMissingRows > 0 {
			acc.m.HistoricalImageCoverageUnknown = true
		}
	}
	return acc
}

func billingDiscountKeyFromProjection(c BillingDiscountCombination) billingDiscountCombinationKey {
	key := billingDiscountCombinationKey{
		groupId: c.GroupId, groupName: c.GroupName, groupRatioSource: c.GroupRatioSource,
		model: c.ModelName, mode: c.BillingMode, contractApplicable: c.ContractApplicable,
		contractId: c.ContractId, contractIdKnown: c.ContractIdKnown, contractVersion: c.ContractVersion,
	}
	if c.GroupRatio != nil {
		key.hasGroupRatio, key.groupRatio = true, *c.GroupRatio
	}
	if c.ContractRatio != nil {
		key.hasContractRatio, key.contractRatio = true, *c.ContractRatio
	}
	return key
}
