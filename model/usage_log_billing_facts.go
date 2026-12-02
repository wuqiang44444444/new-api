package model

import (
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"
)

// Legacy log pages open the detail dialog from the list payload. They can
// project recorded amounts directly, including from a ClickHouse log source.
func attachUsageLogPageBillingFacts(logs []*Log) error {
	for _, log := range logs {
		if err := attachUsageLogBillingFacts(log, nil); err != nil {
			return err
		}
	}
	return nil
}

// Project customer-safe facts from the authorized log before role formatting.
// Historical recovery uses the published line for the same funding event.
func attachUsageLogBillingFacts(log *Log, reportDB *gorm.DB) error {
	if log.Type != LogTypeConsume {
		return nil
	}
	scanned := customerBillingLogScanRow(log)
	fact := customerExportScanFact(scanned)
	parsed := parseBillingReconciliationLog(fact)
	row := buildCustomerExportRow(scanned, fact, parsed)
	legacyZeroCompletion := log.Quota == 0 && parsed.taskID != "" && !row.ImageTaskFullyRefunded &&
		strings.HasPrefix(log.RequestId, taskBillingDeliveryRequestPrefix) && strings.HasSuffix(log.RequestId, ":complete")
	if row.CountsTowardBill && (!row.OriginalExact || legacyZeroCompletion) && !parsed.fundingAdjustmentFailed && log.Quota >= 0 && reportDB != nil {
		published, found, err := publishedUsageLogBillingFacts(reportDB, log)
		switch {
		case err != nil:
			if !row.OriginalExact {
				row.EstimateReasons = mergeBillingEstimateReasons(row.EstimateReasons, "published_billing_evidence_unavailable")
			}
		case found:
			if !published.ImageTaskFullyRefunded || (legacyZeroCompletion && !parsed.unavailable && !parsed.imageRefundEvidenceConflict) {
				mergePublishedUsageLogBillingFacts(&row, published, legacyZeroCompletion)
			}
		}
	}
	return setBillingLogFacts(log, row)
}

func mergePublishedUsageLogBillingFacts(row *CustomerExportRow, published CustomerExportRow, legacyZeroCompletion bool) {
	conflictingCompletion := legacyZeroCompletion && !published.OriginalExact &&
		slices.Contains(published.EstimateReasons, BillingEstimateInvalidFacts)
	if !row.OriginalExact || conflictingCompletion {
		row.RecordedOriginal = published.RecordedOriginal
		row.OriginalExact = published.OriginalExact
		row.OriginalSource = published.OriginalSource
		row.QualityStatus = published.QualityStatus
		row.EstimateReasons = published.EstimateReasons
	}
	if published.ImageTaskFullyRefunded && row.OriginalExact && row.RecordedOriginal == "0" {
		row.ImageTaskFullyRefunded = true
		row.BillingMode = published.BillingMode
		row.BillableImageCount = published.BillableImageCount
		row.ImagePrecharge = published.ImagePrecharge
	}
}

func publishedUsageLogBillingFacts(db *gorm.DB, log *Log) (CustomerExportRow, bool, error) {
	day := time.Unix(log.CreatedAt, 0).In(UsageAnalyticsZone())
	start := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, day.Location()).Unix()
	var line billingReportLine
	result := db.Table("billing_report_lines AS line").Select("line.customer, line.request_id, line.token_id, line.channel_id, line.group_name").
		Joins("JOIN billing_report_heads AS head ON head.generation = line.generation AND head.start = ?", start).
		Joins("JOIN billing_report_generations AS generation ON generation.id = head.generation AND generation.original_replay_version = ? AND generation.published = ?", CustomerOriginalReplayVersion, true).
		Where("COALESCE(generation.historical_source, '') <> ?", dailyReportSourceMissing).
		Where("line.source_id = ? AND line.user_id = ? AND line.created_at = ? AND line.log_type = ? AND line.customer_charge = ? AND line.fund_group <> ?",
			log.Id, log.UserId, log.CreatedAt, log.Type, log.Quota, "").
		Limit(1).Find(&line)
	if result.Error != nil || result.RowsAffected == 0 {
		return CustomerExportRow{}, false, result.Error
	}
	published, err := line.customerDetail()
	if (published.Export.ImageTaskFullyRefunded || strings.HasPrefix(log.RequestId, taskBillingDeliveryRequestPrefix)) &&
		(line.RequestID != log.RequestId || line.TokenID != log.TokenId || line.ChannelID != log.ChannelId || line.GroupName != log.Group) {
		return CustomerExportRow{}, false, err
	}
	return published.Export, published.Export.CountsTowardBill, err
}
