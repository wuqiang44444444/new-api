package model

import (
	"context"
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

var errRetainedUsageEvidenceInsufficient = errors.New("retained task evidence does not cover the published usage")

func hasRetainedCrossDayImageDelivery(ctx context.Context, db *gorm.DB, start int64) (bool, error) {
	if err := usageReportBeforeBatch(ctx); err != nil {
		return false, err
	}
	end := start + billingReportDaySeconds
	readCtx, stop := withDailyReportReadDeadline(ctx)
	defer stop()
	var delivery struct{ ID int64 }
	err := db.WithContext(readCtx).Table("tasks AS task").Select("delivery.id").
		Joins("JOIN task_billing_deliveries AS delivery ON delivery.task_row_id = task.id").
		Where("task.finish_time >= ? AND task.finish_time < ? AND task.client_protocol = ?", start, end, TaskClientProtocolImageOpenAIV1).
		Where("delivery.event = ? AND delivery.delivered_at > 0 AND delivery.suppress_log = ? AND delivery.before_quota > 0 AND delivery.after_quota = 0", "complete", false).
		Where("delivery.created_at < ? OR delivery.created_at >= ?", start, end).
		Limit(1).Find(&delivery).Error
	return delivery.ID > 0, err
}

// Match the frozen customer and channel dimensions without billing mode:
// recategorizing an existing refund is the purpose of this reconstruction.
type retainedUsageKey struct {
	user, token, channel int
	model, mode          string
	fallback             bool
}

// sameSourceVersion is zero for retained-task recovery and otherwise is the
// previous meter version of a rebuild over the same raw source boundary.
func verifyRetainedUsageCoverage(ctx context.Context, db *gorm.DB, previous string, agg *usageAggregation, sameSourceVersion int) error {
	return compareRetainedUsageCoverage(ctx, db, previous, agg, sameSourceVersion, nil)
}

func compareRetainedUsageCoverage(ctx context.Context, db *gorm.DB, previous string, agg *usageAggregation, sameSourceVersion int, imageChanges historicalImageChanges) error {
	candidate := make(map[retainedUsageKey]*usageMetricsAcc)
	// Retained task refund recovery may reclassify billing mode. A media-only
	// upgrade of identical raw sources must preserve that dimension too.
	billingMode := func(mode string) string {
		if sameSourceVersion != 0 {
			return mode
		}
		return ""
	}
	for key, metrics := range agg.customer {
		mergeRetainedUsage(candidate, retainedUsageKey{user: key.user, token: key.token, model: key.model, mode: billingMode(key.billingMode)}, metrics)
	}
	for key, metrics := range agg.upstream {
		mergeRetainedUsage(candidate, retainedUsageKey{channel: key.channel, model: key.model, fallback: key.fallback, mode: billingMode(key.mode)}, metrics)
	}
	for after := -1; ; {
		if err := usageReportBeforeBatch(ctx); err != nil {
			return err
		}
		var published []usageReportDayRow
		readCtx, stop := withDailyReportReadDeadline(ctx)
		err := db.WithContext(readCtx).Select("user_id", "payload", "overview").
			Where("generation = ? AND user_id > ?", previous, after).Order("user_id").Limit(16).Find(&published).Error
		stop()
		if err != nil {
			return err
		}
		for _, row := range published {
			after = row.UserID
			readCtx, stop := withDailyReportReadDeadline(ctx)
			raw, err := dailyReportPayload(readCtx, db, previous, reportUsagePayload, row.UserID, row.Payload)
			stop()
			if err != nil {
				return err
			}
			var data usageReportDayData
			if raw != "" {
				if err := common.UnmarshalJsonStr(raw, &data); err != nil {
					return err
				}
			}
			if row.Overview != "" && len(data.Customers) == 0 {
				return fmt.Errorf("%w: missing_frozen_detail", errRetainedUsageEvidenceInsufficient)
			}
			for _, notice := range data.PendingRefunds {
				if agg.taskByIdentity[usageTaskIdentity(row.UserID, notice.TaskID)] == nil {
					return fmt.Errorf("%w: missing_pending_refund", errRetainedUsageEvidenceInsufficient)
				}
			}
			prior := make(map[retainedUsageKey]*usageMetricsAcc)
			for _, leaf := range data.Customers {
				mergeRetainedUsage(prior, retainedUsageKey{user: row.UserID, token: leaf.Token, model: leaf.Model, mode: billingMode(leaf.BillingMode)}, leaf.Metrics.accumulator())
			}
			for _, leaf := range data.Upstream {
				mergeRetainedUsage(prior, retainedUsageKey{channel: leaf.Channel, model: leaf.Model, fallback: leaf.Fallback, mode: billingMode(leaf.Mode)}, leaf.Metrics.accumulator())
			}
			for key, older := range prior {
				current := candidate[key]
				if reason := retainedUsageDifference(current, older, sameSourceVersion); reason != "" {
					return fmt.Errorf("%w: %s", errRetainedUsageEvidenceInsufficient, reason)
				}
				if imageChanges != nil {
					oldInput, oldKnown := older.m.TokenDetails["image_input"]
					newInput, newKnown := current.m.TokenDetails["image_input"]
					oldOutput, oldOutputKnown := older.m.TokenDetails["image_output"]
					newOutput, newOutputKnown := current.m.TokenDetails["image_output"]
					if oldOutput != newOutput || oldOutputKnown != newOutputKnown {
						return fmt.Errorf("%w: confirmed_image_output_changed", errRetainedUsageEvidenceInsufficient)
					}
					if oldInput != newInput || oldKnown != newKnown {
						imageChanges["image_input"] = struct{}{}
					}
					if older.m.ImageInputMissingRows != current.m.ImageInputMissingRows {
						imageChanges["image_input_missing_rows"] = struct{}{}
					}
				}
				delete(candidate, key)
			}
		}
		if len(published) < 16 {
			break
		}
	}
	if len(candidate) != 0 {
		return fmt.Errorf("%w: additional_groups", errRetainedUsageEvidenceInsufficient)
	}
	return nil
}

func mergeRetainedUsage(totals map[retainedUsageKey]*usageMetricsAcc, key retainedUsageKey, metrics *usageMetricsAcc) {
	if totals[key] == nil {
		totals[key] = &usageMetricsAcc{}
	}
	totals[key].merge(metrics)
}

func retainedUsageDifference(next, prior *usageMetricsAcc, sameSourceVersion int) string {
	if next == nil {
		return "missing_group"
	}
	old, current := prior.m, next.m
	if current.TotalCalls != old.TotalCalls || current.SuccessCalls != old.SuccessCalls ||
		current.FailureCalls != old.FailureCalls || current.CancelledCalls != old.CancelledCalls ||
		current.OtherResultCalls != old.OtherResultCalls {
		return "call_counts"
	}
	if current.GrossQuota != old.GrossQuota || current.RefundQuota != old.RefundQuota ||
		current.UnlinkedRefundQuota != old.UnlinkedRefundQuota {
		return "funding_amount"
	}
	if current.RowsMissingMoney > old.RowsMissingMoney || current.RowsMoneyPending > old.RowsMoneyPending ||
		current.RowsMissingTokens > old.RowsMissingTokens ||
		current.ImageCountMissingRows > old.ImageCountMissingRows ||
		(old.ActualImageCount != nil && (current.ActualImageCount == nil || *current.ActualImageCount < *old.ActualImageCount)) ||
		current.BillableImageMissingRows > old.BillableImageMissingRows ||
		current.SecondsMissingRows > old.SecondsMissingRows ||
		(prior.originalKnown && !prior.originalIncomplete && (!next.originalKnown || next.originalIncomplete)) {
		return "missing_evidence"
	}
	if current.InputTokens < old.InputTokens || current.OutputTokens < old.OutputTokens ||
		current.CacheReadTokens < old.CacheReadTokens || current.CacheWriteTokens < old.CacheWriteTokens ||
		current.ImageCount < old.ImageCount || (old.ImageCountKnown && !current.ImageCountKnown) ||
		(old.BillableImages != nil && (current.BillableImages == nil || *current.BillableImages < *old.BillableImages)) ||
		(prior.secondsKnown && (!next.secondsKnown || next.seconds.LessThan(prior.seconds))) {
		return "usage_total_decreased"
	}
	if sameSourceVersion != 0 {
		if old.RowsMissingTokens == 0 && (current.InputTokens != old.InputTokens || current.OutputTokens != old.OutputTokens ||
			current.CacheReadTokens != old.CacheReadTokens || current.CacheWriteTokens != old.CacheWriteTokens) {
			return "token_totals"
		}
		if prior.originalKnown && !prior.originalIncomplete && !next.original.Equal(prior.original) {
			return "original_amount"
		}
	}
	for meter, count := range old.TokenDetails {
		if current.TokenDetails[meter] >= count {
			continue // The frozen amount is still covered without applying a correction.
		}
		if sameSourceVersion != 0 && sameSourceVersion < imageEvidenceUsageMeterVersion && meter == "image_output" {
			if current.legacyImageInputAsOutput > count {
				return "token_submeter"
			}
			count -= current.legacyImageInputAsOutput
		}
		if current.TokenDetails[meter] < count {
			return "token_submeter"
		}
	}
	return ""
}
