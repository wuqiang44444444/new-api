package model

import (
	"context"
	"slices"
	"time"

	"gorm.io/gorm"
)

// Bounded keyset reads share customer refund evidence recovery. New arrivals
// cannot extend the scan, and no log cursor is held during primary DB reads.
func scanReplayLogs(ctx context.Context, start, end, upper int64, userID int, consume func(Log, parsedBillingReconciliationLog) error) error {
	const timeout = 5 * time.Second
	query := usageReportLogDB(ctx).Model(&Log{}).Where("type IN ? AND created_at >= ? AND created_at < ?", []int{LogTypeConsume, LogTypeRefund}, start, end)
	if userID > 0 {
		query = query.Where("user_id=?", userID)
	}
	cursor, err := dailyReportFirstLogCursor(ctx, query, upper, timeout)
	if err != nil {
		return err
	}
	var logs []struct {
		Log       `gorm:"embedded"`
		GroupName string
	}
	var facts []billingReconciliationLog
	var parsed []parsedBillingReconciliationLog
	for cursor < upper {
		clear(logs)
		logs = logs[:0]
		columns := "id, user_id, token_id, token_name, channel_id, model_name, type, created_at, prompt_tokens, completion_tokens, quota, content, other, request_id, upstream_request_id, is_stream, " + billingStatementGroupSelect()
		columns += ", username, use_time"
		var evidence billingStatementRefundEvidence
		err := executeDailyReportBatch(ctx, func(ctx context.Context) error {
			batchCtx, stop := context.WithTimeout(ctx, timeout)
			defer stop()
			if err := query.Session(&gorm.Session{}).WithContext(batchCtx).Select(columns).Where("id > ? AND id <= ?", cursor, upper).Order("id ASC").Limit(dailyReportReadBatchSize(batchCtx, 500)).Find(&logs).Error; err != nil {
				return err
			}
			facts = slices.Grow(facts[:0], len(logs))[:len(logs)]
			parsed = slices.Grow(parsed[:0], len(logs))[:len(logs)]
			var refunds []billingReconciliationLog
			var refundParsed []parsedBillingReconciliationLog
			for i, log := range logs {
				facts[i] = upstreamBillingLogFact(log.Log, log.GroupName)
				facts[i].sourceID = int64(log.Id)
				parsed[i] = parseBillingReconciliationLog(facts[i])
				if log.Type == LogTypeRefund {
					refunds = append(refunds, facts[i])
					refundParsed = append(refundParsed, parsed[i])
				}
			}
			var err error
			evidence, err = buildBillingStatementRefundEvidence(batchCtx, refunds, refundParsed)
			if err != nil {
				return err
			}
			return resolveBillingExportTaskStreams(batchCtx, facts, parsed)
		})
		if err != nil {
			return err
		}
		if len(logs) == 0 {
			break
		}
		for i, log := range logs {
			evidence.apply(facts[i], &parsed[i])
			projectFrozenChargeReplay(facts[i], &parsed[i])
			if err := resolveCustomerOriginalReplay(ctx, facts[i], &parsed[i]); err != nil {
				return err
			}
			log.Log.Group = log.GroupName
			if err := consume(log.Log, parsed[i]); err != nil {
				return err
			}
		}
		cursor = int64(logs[len(logs)-1].Id)
	}
	return nil
}

func upstreamBillingLogFact(log Log, groupName string) billingReconciliationLog {
	return billingReconciliationLog{RequestId: log.RequestId, UserId: log.UserId, TokenId: log.TokenId, TokenName: log.TokenName, ChannelId: log.ChannelId, ModelName: log.ModelName, Type: log.Type, CreatedAt: log.CreatedAt, PromptTokens: log.PromptTokens, CompletionTokens: log.CompletionTokens, Quota: log.Quota, Content: log.Content, Other: log.Other, GroupName: groupName}
}
