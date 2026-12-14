package model

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type HistoricalImageReportReview struct {
	Date    string                          `json:"date"`
	Usage   HistoricalImageProjectionReview `json:"usage"`
	Billing HistoricalImageProjectionReview `json:"billing"`
}

type HistoricalImageProjectionReview struct {
	Generation    string   `json:"generation,omitempty"`
	UpperLogID    int64    `json:"upper_log_id,omitempty"`
	Status        string   `json:"status"`
	Reason        string   `json:"reason,omitempty"`
	ChangedFields []string `json:"changed_fields,omitempty"`
}

type historicalImageChanges map[string]struct{}

func (changes historicalImageChanges) fields() []string {
	fields := make([]string, 0, len(changes))
	for field := range changes {
		fields = append(fields, field)
	}
	slices.Sort(fields)
	return fields
}

// RequestHistoricalImageReportRepair is the explicit approval boundary for a
// currently published report. The worker continues to own rebuilds.
func RequestHistoricalImageReportRepair(ctx context.Context, date, kind, expected string) error {
	if BillingStatementsPaused() {
		return ErrBillingStatementMaintenanceActive
	}
	day, err := time.ParseInLocation(time.DateOnly, date, UsageAnalyticsZone())
	if err != nil || day.Unix() <= 0 || day.AddDate(0, 0, 1).After(time.Now()) ||
		(kind != DailyReportUsage && kind != DailyReportBilling) || len(expected) != BillingReportGenerationIDLength {
		return common.NewMessage("Invalid billing report date")
	}
	write, cancel := context.WithTimeout(ctx, dailyReportBatchTimeout(ctx))
	defer cancel()
	return usageReportMainDB(ctx).WithContext(write).Transaction(func(tx *gorm.DB) error {
		current, err := historicalImageRepairHead(lockForUpdate(tx), day.Unix(), kind)
		if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && current != expected {
			return common.NewMessage("Billing report changed since review")
		}
		if err != nil {
			return err
		}
		request := billingReportRebuild{Start: day.Unix(), RequestedAt: time.Now().UnixNano(), RepairKind: kind, ExpectedGeneration: expected}
		create := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&request)
		if create.Error != nil || create.RowsAffected == 1 {
			return create.Error
		}
		var queued billingReportRebuild
		if err := tx.Where("start = ?", day.Unix()).Take(&queued).Error; err != nil {
			return err
		}
		if queued.RepairKind != kind || queued.ExpectedGeneration != expected {
			return common.NewMessage("Billing report changed since review")
		}
		return nil
	})
}

func historicalImageRepairHead(db *gorm.DB, start int64, kind string) (string, error) {
	if kind == DailyReportUsage {
		var head usageReportDay
		err := db.Select("generation").Where("start = ?", start).Take(&head).Error
		return head.Generation, err
	}
	var head billingReportHead
	err := db.Select("generation").Where("start = ?", start).Take(&head).Error
	return head.Generation, err
}

// InspectHistoricalImageReports compares the narrow legacy image correction
// to current frozen reports without building or queueing a candidate.
func InspectHistoricalImageReports(ctx context.Context, day time.Time) (HistoricalImageReportReview, error) {
	return inspectHistoricalImageReports(ctx, day, "")
}

func inspectHistoricalImageReports(ctx context.Context, day time.Time, kind string) (HistoricalImageReportReview, error) {
	out := HistoricalImageReportReview{Date: day.Format(time.DateOnly)}
	db := usageReportMainDB(ctx).WithContext(ctx)
	var usage usageReportDay
	if kind != DailyReportBilling {
		if err := db.Where("start = ? AND meter_version = ?", day.Unix(), usageReportMeterVersion).Limit(1).Find(&usage).Error; err != nil {
			return out, err
		}
	}
	var billing billingReportGeneration
	if kind != DailyReportUsage {
		if err := db.Table("billing_report_generations AS g").Select("g.*").
			Joins("JOIN billing_report_heads AS h ON h.generation = g.id").
			Where("h.start = ? AND g.published = ? AND g.original_replay_version = ? AND g.detail_projection_version = ?",
				day.Unix(), true, CustomerOriginalReplayVersion, CustomerBillingDetailProjectionVersion).
			Limit(1).Find(&billing).Error; err != nil {
			return out, err
		}
	}
	out.Usage = HistoricalImageProjectionReview{Generation: usage.Generation, UpperLogID: usage.UpperLogID, Status: "out_of_scope"}
	out.Billing = HistoricalImageProjectionReview{Generation: billing.ID, UpperLogID: billing.UpperLogID, Status: "out_of_scope"}
	var usagePotential bool
	billingChanges := make(historicalImageChanges)
	billingUpper, usageUpper := billing.UpperLogID, usage.UpperLogID
	if billing.HistoricalSource != "" {
		billingUpper = 0
	}
	if usage.HistoricalSource != "" {
		usageUpper = 0
	}
	upper := max(usageUpper, billingUpper)
	var offset int
	pageSize := dailyReportReadBatchSize(ctx, 200)
	for upper > 0 {
		if err := usageReportBeforeBatch(ctx); err != nil {
			return out, err
		}
		var logs []Log
		err := executeDailyReportBatch(ctx, func(ctx context.Context) error {
			read, stop := withDailyReportReadDeadline(ctx)
			defer stop()
			return dailyReportLogQuery(read, day.Unix(), day.AddDate(0, 0, 1).Unix(), upper, []int{LogTypeConsume}).
				WithContext(read).Where("id > ? AND other LIKE ?", offset, `%"image_output"%`).
				Order("id").Limit(pageSize).Find(&logs).Error
		})
		if err != nil {
			return out, err
		}
		for _, log := range logs {
			offset = log.Id
			var other map[string]any
			if common.UnmarshalJsonStr(log.Other, &other) != nil {
				continue
			}
			admin, _ := other["admin_info"].(map[string]any)
			fact := upstreamBillingLogFact(log, log.Group)
			parsed := parseBillingReconciliationLog(fact)
			legacy, estimated := legacyImageInputWithoutBillingMeter(other, admin, &parsed.inputTokens, parsed.recordedInputTokens)
			if parsed.inputTokensUnavailable || legacy == nil {
				continue
			}
			// The rollout's existing Gemini evidence already interpreted
			// these logs. Only the newly admitted shape can cause a change.
			if recognized, _ := geminiImageInput(other, admin, &parsed.inputTokens, parsed.recordedInputTokens); recognized != nil {
				continue
			}
			usagePotential = usagePotential || int64(log.Id) <= usageUpper
			if !estimated && int64(log.Id) <= billingUpper && out.Billing.Reason == "" {
				err := inspectFrozenLegacyImageInput(ctx, db, billing.ID, log, other, parsed, billingChanges)
				if errors.Is(err, errDailyReportCoverageDecreased) {
					out.Billing.Reason = "frozen_line_mismatch"
				} else if err != nil {
					return out, err
				}
			}
		}
		if len(logs) < pageSize {
			break
		}
	}
	if err := finishHistoricalImageReview(ctx, day, DailyReportBilling, billing.Rows, billing.HistoricalSource, len(billingChanges) > 0, &out.Billing); err != nil {
		return out, err
	}
	if err := finishHistoricalImageReview(ctx, day, DailyReportUsage, usage.SourceRows, usage.HistoricalSource, usagePotential, &out.Usage); err != nil {
		return out, err
	}
	if out.Billing.Status == "different" {
		out.Billing.ChangedFields = billingChanges.fields()
	}
	if out.Usage.Status == "different" {
		period, err := ResolveUsageAnalyticsPeriod(UsageAnalyticsPeriodDay, out.Date, common.GetTimestamp())
		if err != nil {
			return out, err
		}
		agg, err := runUsageAggregation(withDailyReportLogOrder(ctx), period,
			usageViewOptions{WantCustomer: true, WantUpstream: true, LogUpper: &usage.UpperLogID})
		if err != nil {
			return out, err
		}
		changes := make(historicalImageChanges)
		err = compareRetainedUsageCoverage(ctx, db, usage.Generation, agg, usage.MeterVersion, changes)
		if errors.Is(err, errRetainedUsageEvidenceInsufficient) {
			out.Usage.Status, out.Usage.Reason = "review", err.Error()
		} else if err != nil {
			return out, err
		} else if len(changes) == 0 {
			out.Usage.Status = "equivalent"
		} else {
			out.Usage.ChangedFields = changes.fields()
		}
	}
	return out, nil
}

func finishHistoricalImageReview(ctx context.Context, day time.Time, kind string, oldRows int64, historicalSource string, changed bool, out *HistoricalImageProjectionReview) error {
	if out.Generation == "" {
		return nil
	}
	if historicalSource != "" {
		out.Status, out.Reason = "review", "frozen_source"
		return nil
	}
	coverage, err := readDailyReportDateCoverage(ctx, day.Unix(), kind, out.UpperLogID)
	if err != nil {
		return err
	}
	switch {
	case coverage.Rows != oldRows:
		out.Status, out.Reason = "review", "old_source_rows"
	case out.Reason != "":
		out.Status = "review"
	case changed:
		out.Status = "different"
	default:
		out.Status = "equivalent"
	}
	return nil
}

func inspectFrozenLegacyImageInput(ctx context.Context, db *gorm.DB, generation string, log Log, other map[string]any, parsed parsedBillingReconciliationLog, changes historicalImageChanges) error {
	if err := usageReportBeforeBatch(ctx); err != nil {
		return err
	}
	var line billingReportLine
	err := executeDailyReportBatch(ctx, func(ctx context.Context) error {
		read, stop := withDailyReportReadDeadline(ctx)
		defer stop()
		return billingLinesForGeneration(db.WithContext(read), generation).Select("source_id", "customer", "user_id", "token_id", "channel_id", "customer_model", "customer_charge").
			Where("generation = ? AND source_id = ?", generation, log.Id).Take(&line).Error
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return errDailyReportCoverageDecreased
	}
	if err != nil || line.Customer == "" {
		return err
	}
	if line.UserID != log.UserId || line.TokenID != log.TokenId || line.ChannelID != log.ChannelId ||
		line.CustomerModel != parsed.customerModel || line.CustomerCharge != int64(log.Quota) {
		return errDailyReportCoverageDecreased
	}
	detail, err := line.customerDetail()
	if err != nil {
		return err
	}
	prior := detail.Export.StatementInputTokenBreakdown()
	detail.Export.CustomerInputTokenBreakdown = nil
	detail.Export.FreezeStatementInputTokens(other, parsed.recordedInputTokens)
	next := detail.Export.StatementInputTokenBreakdown()
	if prior.InputImageTokens != nil && !equalImageUsageCount(prior.InputImageTokens, next.InputImageTokens) ||
		prior.InputTextTokens != nil && !equalImageUsageCount(prior.InputTextTokens, next.InputTextTokens) {
		return errDailyReportCoverageDecreased
	}
	if prior.InputImageTokens == nil && next.InputImageTokens != nil {
		changes["input_image_tokens"] = struct{}{}
	}
	if prior.InputTextTokens == nil && next.InputTextTokens != nil {
		changes["input_text_tokens"] = struct{}{}
	}
	return nil
}
