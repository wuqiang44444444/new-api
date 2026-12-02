package model

import (
	"context"

	"time"

	"gorm.io/gorm"
)

// ScanUpstreamCancellations inspects the original metering records. For a
// published scope, the frozen report still owns URL, channel and row membership.
func ScanUpstreamCancellations(ctx context.Context, filter UpstreamBillingDetailFilter, visit func(UpstreamCancellationCandidate) error) error {
	const batchSize = 250
	query := LOG_DB.WithContext(ctx).Model(&Log{}).
		Where("type = ? AND channel_id IN ? AND created_at BETWEEN ? AND ? AND is_stream = ? AND other LIKE ?",
			LogTypeConsume, filter.ChannelIds, filter.Start, filter.End, true, "%client_gone%")
	var upper, cursor int64
	if err := query.Session(&gorm.Session{}).Select("id").Order("id DESC").Limit(1).Scan(&upper).Error; err != nil {
		return err
	}
	for {
		var logs []Log
		if err := query.Session(&gorm.Session{}).Where("id > ? AND id <= ?", cursor, upper).Order("id").Limit(batchSize).Find(&logs).Error; err != nil {
			return err
		}
		if len(logs) == 0 {
			return nil
		}
		cursor = int64(logs[len(logs)-1].Id)
		var ids []int64
		for _, log := range logs {
			ids = append(ids, int64(log.Id))
		}
		var allowed map[int64]bool
		if report := BillingReportFromContext(ctx); report != nil {
			var published []int64
			if err := report.upstreamLines(ctx, filter).Where("source_id IN ?", ids).Pluck("source_id", &published).Error; err != nil {
				return err
			}
			allowed = make(map[int64]bool, len(published))
			for _, id := range published {
				allowed[id] = true
			}
		}
		receipts, err := upstreamUsageReceipts(ctx, ids)
		if err != nil {
			return err
		}
		for _, log := range logs {
			id := int64(log.Id)
			if allowed != nil && !allowed[id] {
				continue
			}
			fields, ok := decodeUpstreamCancellation(log)
			if !ok {
				continue
			}
			fact := upstreamBillingLogFact(log, log.Group)
			parsed := parseBillingReconciliationLog(fact)
			item := projectUpstreamBillingDetail(log, fact, parsed, false)
			if item.Cancellation == nil ||
				(filter.ProviderModel != "" && item.ProviderModel != filter.ProviderModel) ||
				(filter.BillingMode != "" && item.BillingMode != filter.BillingMode) {
				continue
			}
			detail := item.Cancellation
			if rec, found := receipts[id]; found && rec.ChannelID == log.ChannelId && rec.RequestID == log.RequestId &&
				log.RequestId != "" && detail.Confirmed == nil {
				detail.setConfirmed(rec.Usage, "sub2api")
				detail.Receipt = &rec
			}
			if err := visit(UpstreamCancellationCandidate{
				LogID: id, ChannelID: log.ChannelId, CreatedAt: log.CreatedAt,
				RequestID: log.RequestId, Call: fields.AdminInfo.Call, Detail: detail,
			}); err != nil {
				return err
			}
		}
		if len(logs) < batchSize {
			return nil
		}
	}
}

func UpstreamCancellationReportPending(ctx context.Context, timestamps []int64) (bool, error) {
	seen := make(map[int64]bool)
	var days []int64
	for _, at := range timestamps {
		day := upstreamCancellationDay(at)
		if !seen[day] {
			seen[day] = true
			days = append(days, day)
		}
	}
	if len(days) == 0 {
		return false, nil
	}
	var starts []int64
	err := DB.WithContext(ctx).Model(&billingReportRebuild{}).Where("start IN ?", days).Limit(1).Pluck("start", &starts).Error
	return len(starts) > 0, err
}

func upstreamCancellationDay(at int64) int64 {
	t := time.Unix(at, 0).In(UsageAnalyticsZone())
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location()).Unix()
}
