package model

import (
	"context"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

type upstreamCancellationIdentity struct {
	channel int
	request string
	logID   int64
}

func cancellationIdentity(channel int, request string, logID int64) upstreamCancellationIdentity {
	if request == "" {
		return upstreamCancellationIdentity{channel: channel, logID: logID}
	}
	return upstreamCancellationIdentity{channel: channel, request: request}
}

func cancellationEvidencePriority(detail *UpstreamCancellationDetail) int {
	switch detail.Source {
	case "sub2api":
		return 2
	case "reported":
		return 1
	default:
		return 0
	}
}

func preferCancellation(detail *UpstreamCancellationDetail, id int64, previous *UpstreamCancellationDetail, previousID int64) bool {
	if previous == nil {
		return true
	}
	p, old := cancellationEvidencePriority(detail), cancellationEvidencePriority(previous)
	return p > old || p == old && id < previousID
}

// ScanUpstreamCancellations uses frozen billing facts where available. Original
// logs add private call identity and backfill the metadata of pre-feature reports.
func ScanUpstreamCancellations(ctx context.Context, filter UpstreamBillingDetailFilter, visit func(UpstreamCancellationCandidate) error) error {
	const batchSize = 250
	byLog := make(map[int64]UpstreamCancellationCandidate)
	report := BillingReportFromContext(ctx)
	if report != nil {
		var cursor int64
		for {
			var rows []billingReportLine
			if err := report.upstreamLines(ctx, filter).Select("source_id, channel_id, created_at, request_id, url_key, upstream").
				Where("source_id > ? AND upstream LIKE ?", cursor, `%"cancellation":%`).
				Order("source_id").Limit(batchSize).Find(&rows).Error; err != nil {
				return err
			}
			for _, row := range rows {
				var frozen billingReportUpstreamLine
				if err := common.UnmarshalJsonStr(string(row.Upstream), &frozen); err != nil {
					return err
				}
				if detail := frozen.Cancellation; detail != nil {
					detail.restoreMeterEvidence(frozen.DataQuality)
					byLog[row.SourceID] = UpstreamCancellationCandidate{
						LogID: row.SourceID, ChannelID: row.ChannelID, CreatedAt: row.CreatedAt,
						RequestID: row.RequestID, Detail: detail, ReportURL: row.URLKey,
					}
				}
				cursor = row.SourceID
			}
			if len(rows) < batchSize {
				break
			}
		}
	}
	query := LOG_DB.WithContext(ctx).Model(&Log{}).
		Where("type = ? AND channel_id IN ? AND created_at BETWEEN ? AND ? AND is_stream = ? AND other LIKE ?",
			LogTypeConsume, filter.ChannelIds, filter.Start, filter.End, true, "%client_gone%")
	var upper, cursor int64
	if err := query.Session(&gorm.Session{}).Select("id").Order("id DESC").Limit(1).Scan(&upper).Error; err != nil {
		return err
	}
	for cursor < upper {
		var logs []Log
		if err := query.Session(&gorm.Session{}).Where("id > ? AND id <= ?", cursor, upper).Order("id").Limit(batchSize).Find(&logs).Error; err != nil {
			return err
		}
		if len(logs) == 0 {
			break
		}
		cursor = int64(logs[len(logs)-1].Id)
		var allowed map[int64]string
		if report != nil {
			var ids []int64
			for _, log := range logs {
				if _, found := byLog[int64(log.Id)]; !found {
					ids = append(ids, int64(log.Id))
				}
			}
			allowed = make(map[int64]string, len(ids))
			if len(ids) > 0 {
				var rows []billingReportLine
				if err := report.upstreamLines(ctx, filter).Select("source_id, url_key").Where("source_id IN ?", ids).Find(&rows).Error; err != nil {
					return err
				}
				for _, row := range rows {
					allowed[row.SourceID] = row.URLKey
				}
			}
		}
		for _, log := range logs {
			id := int64(log.Id)
			fields, ok := decodeUpstreamCancellation(log)
			if !ok {
				continue
			}
			if row, found := byLog[id]; found {
				if row.RequestID == log.RequestId && row.ChannelID == log.ChannelId && row.CreatedAt == log.CreatedAt {
					row.Call, row.SourceRetained = fields.AdminInfo.Call, true
					byLog[id] = row
				}
				continue
			}
			reportURL, inScope := allowed[id]
			if allowed != nil && !inScope {
				continue
			}
			fact := upstreamBillingLogFact(log, log.Group)
			item := projectUpstreamBillingDetail(log, fact, parseBillingReconciliationLog(fact), false)
			if item.Cancellation == nil || (filter.ProviderModel != "" && item.ProviderModel != filter.ProviderModel) ||
				(filter.ProviderModelFallback != nil && item.ProviderModelFallback != *filter.ProviderModelFallback) ||
				(filter.BillingMode != "" && item.BillingMode != filter.BillingMode) {
				continue
			}
			byLog[id] = UpstreamCancellationCandidate{
				LogID: id, ChannelID: log.ChannelId, CreatedAt: log.CreatedAt, RequestID: log.RequestId,
				Call: fields.AdminInfo.Call, Detail: item.Cancellation, SourceRetained: true, ReportURL: reportURL,
			}
		}
	}
	ids := make([]int64, 0, len(byLog))
	for id := range byLog {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	canonical := make(map[upstreamCancellationIdentity]UpstreamCancellationCandidate, len(ids))
	for offset := 0; offset < len(ids); offset += batchSize {
		batch := ids[offset:min(offset+batchSize, len(ids))]
		receipts, err := upstreamUsageReceipts(ctx, batch)
		if err != nil {
			return err
		}
		bindings, err := upstreamUsageBindings(ctx, batch)
		if err != nil {
			return err
		}
		for _, id := range batch {
			row := byLog[id]
			if receipt, found := receipts[id]; found {
				row.Detail.ApplyReceipt(receipt, row.ChannelID, row.RequestID)
			}
			if binding, found := bindings[id]; found && binding.ChannelID == row.ChannelID && binding.RequestID == row.RequestID {
				row.Binding = &binding
				if row.Call.ID == "" || (row.Call.Version == 0 && binding.CallID == row.Call.ID) {
					row.Call = binding.call()
				}
			}
			key := cancellationIdentity(row.ChannelID, row.RequestID, row.LogID)
			previous := canonical[key]
			if preferCancellation(row.Detail, row.LogID, previous.Detail, previous.LogID) {
				canonical[key] = row
			}
		}
	}
	for _, id := range ids {
		row := byLog[id]
		choice := canonical[cancellationIdentity(row.ChannelID, row.RequestID, id)]
		if choice.LogID == id {
			if err := visit(choice); err != nil {
				return err
			}
		}
	}
	return nil
}

func upstreamCancellationDay(at int64) int64 {
	t := time.Unix(at, 0).In(UsageAnalyticsZone())
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location()).Unix()
}
