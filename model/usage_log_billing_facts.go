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
	generation := db.Table("billing_report_heads AS head").Select("head.generation").
		Joins("JOIN billing_report_generations AS g ON g.id=head.generation AND g.start=head.start").
		Where("head.start=? AND g.original_replay_version=? AND g.published=? AND COALESCE(g.historical_source,'')<>?", start, CustomerOriginalReplayVersion, true, dailyReportSourceMissing)
	var current []string
	if err := generation.Limit(1).Scan(&current).Error; err != nil || len(current) == 0 {
		return CustomerExportRow{}, false, err
	}
	source, closeSource, err := archiveReadDB(db.Statement.Context, db, "billing", log.CreatedAt, log.CreatedAt, log.UserId, current)
	if err != nil {
		return CustomerExportRow{}, false, err
	}
	defer closeSource()
	result := billingLinesForDay(source, start).Model(&billingReportLine{}).Select("customer,request_id,token_id,channel_id,group_name").
		Where("generation=? AND source_id=? AND user_id=? AND created_at=? AND log_type=? AND customer_charge=? AND fund_group<>''",
			current[0], log.Id, log.UserId, log.CreatedAt, log.Type, log.Quota).Limit(1).Find(&line)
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
