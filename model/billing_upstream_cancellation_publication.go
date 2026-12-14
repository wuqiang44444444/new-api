package model

import (
	"context"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
)

type UpstreamCancellationReceiptStatus struct {
	Candidate UpstreamCancellationCandidate
	State     string
	Reason    string
}

func UpstreamCancellationReceiptStates(ctx context.Context, rows []UpstreamCancellationCandidate) ([]UpstreamCancellationReceiptStatus, error) {
	const batchSize = 250
	out := make([]UpstreamCancellationReceiptStatus, 0, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	days := make(map[int64]struct{})
	for _, row := range rows {
		days[upstreamCancellationDay(row.CreatedAt)] = struct{}{}
	}
	var starts []int64
	for day := range days {
		starts = append(starts, day)
	}
	var wanted []int64
	db := DB.WithContext(ctx)
	if err := db.Model(&billingReportRebuild{}).Where("start IN ?", starts).Pluck("start", &wanted).Error; err != nil {
		return nil, err
	}
	queued := make(map[int64]bool)
	for _, day := range wanted {
		queued[day] = true
	}
	var retries []dailyReportRetry
	if err := db.Where("start IN ? AND "+currentDailyReportRetry, starts, usageReportMeterVersion, billingReportReleaseVersion).Find(&retries).Error; err != nil {
		return nil, err
	}
	blocked := make(map[int64]dailyReportRetry)
	for _, retry := range retries {
		if prior, ok := blocked[retry.Start]; !ok || (prior.Kind != DailyReportBilling && retry.Kind == DailyReportBilling) {
			blocked[retry.Start] = retry
		}
	}
	for offset := 0; offset < len(rows); offset += batchSize {
		batch := rows[offset:min(offset+batchSize, len(rows))]
		var ids []int64
		for _, row := range batch {
			ids = append(ids, row.LogID)
		}
		var lines []billingReportLine
		if err := db.Table("billing_report_lines AS line").Select("line.source_id, line.channel_id, line.request_id, line.created_at, line.upstream").
			Joins("JOIN billing_report_heads AS head ON head.generation = line.generation").
			Joins("JOIN billing_report_generations AS gen ON gen.id = head.generation").
			Where("gen.published = ? AND gen.original_replay_version = ? AND gen.detail_projection_version = ? AND COALESCE(gen.historical_source, '') <> ?",
				true, CustomerOriginalReplayVersion, CustomerBillingDetailProjectionVersion, dailyReportSourceMissing).
			Where("head.start >= ? OR head.as_of >= head.start + ?", upstreamCancellationDay(common.GetTimestamp()), billingReportDaySeconds+dailyReportCloseDelay).
			Where("(line.month_start IN ? OR line.month_start IS NULL)", billingLineMonths(starts)).
			Where("head.start IN ? AND line.source_id IN ? AND line.upstream LIKE ?", starts, ids, `%"source":"sub2api"%`).
			Find(&lines).Error; err != nil {
			return nil, err
		}
		published := make(map[int64]billingReportLine, len(lines))
		for _, line := range lines {
			item, err := line.upstreamDetail(false)
			if err != nil {
				return nil, err
			}
			if item.Cancellation != nil && item.Cancellation.Source == "sub2api" {
				published[line.SourceID] = line
			}
		}
		for _, row := range batch {
			day := upstreamCancellationDay(row.CreatedAt)
			status := UpstreamCancellationReceiptStatus{Candidate: row, State: "pending"}
			if line, ok := published[row.LogID]; ok && line.ChannelID == row.ChannelID &&
				line.RequestID == row.RequestID && line.CreatedAt == row.CreatedAt {
				status.State = "published"
			} else if retry, ok := blocked[day]; ok && queued[day] {
				status.Reason = retry.FailureReason
				if retry.FailureReason != "resources" && retry.FailureReason != "related_day" {
					status.State = "failed"
				}
			} else if !queued[day] {
				status.State, status.Reason = "failed", "not_queued"
			}
			out = append(out, status)
		}
	}
	return out, nil
}

// RequeueUnpublishedUpstreamUsage repairs a missing marker without querying
// upstream again. A normal worker retry keeps its existing backoff.
func RequeueUnpublishedUpstreamUsage(ctx context.Context, states []UpstreamCancellationReceiptStatus) error {
	days := make(map[int64]struct{})
	for _, state := range states {
		if state.Reason == "not_queued" && state.Candidate.SourceRetained {
			days[upstreamCancellationDay(state.Candidate.CreatedAt)] = struct{}{}
		}
	}
	if len(days) == 0 {
		return nil
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error { return queueUpstreamUsageRebuilds(tx, days) })
}
