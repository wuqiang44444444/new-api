package model

import (
	"context"
	"github.com/QuantumNous/new-api/common"
	"slices"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Bounded keyset reads share customer refund evidence recovery. New arrivals
// cannot extend the scan, and no log cursor is held during primary DB reads.
func scanUpstreamBillingFacts(ctx context.Context, filter UpstreamBillingDetailFilter, policy BillingStatementReadPolicy, consume func(Log, billingReconciliationLog, parsedBillingReconciliationLog) error) (resultErr error) {
	db := LOG_DB
	if policy.ReadOnlySource {
		db = usageReportLogDB(ctx)
	} else {
		ctx = WithBillingStatementRefundReferenceCache(ctx)
		defer func() {
			if resultErr == nil {
				resultErr = ValidateBillingStatementRefundReferenceCache(ctx)
			}
		}()
	}
	query := db.Model(&Log{}).Where("type IN ? AND created_at >= ? AND created_at <= ?", []int{LogTypeConsume, LogTypeRefund}, filter.Start, filter.End)
	if len(filter.ChannelIds) > 0 {
		query = query.Where("channel_id IN ?", filter.ChannelIds)
	}
	query = upstreamRequestIDCandidates(query, filter.RequestId)
	if filter.UpstreamRequestId != "" {
		query = query.Where("upstream_request_id = ?", filter.UpstreamRequestId)
	}
	// ClickHouse log IDs do not have the SQL export cursor guarantee. Keep
	// its interactive single-cursor behavior; submissions reject this backend.
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		evidence, err := loadBillingStatementRefundEvidence(ctx, query)
		if err != nil {
			return err
		}
		rows, err := query.WithContext(ctx).Order("created_at ASC, id ASC").Rows()
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var log Log
			if err := LOG_DB.ScanRows(rows, &log); err != nil {
				return err
			}
			fact := upstreamBillingLogFact(log, log.Group)
			parsed := parseBillingReconciliationLog(fact)
			evidence.apply(fact, &parsed)
			projectFrozenChargeReplay(fact, &parsed)
			applyCustomerOriginalReplay(fact, &parsed)
			if err := consume(log, fact, parsed); err != nil {
				return err
			}
		}
		return rows.Err()
	}
	var upper int64
	if policy.UpperLogID != nil {
		upper = *policy.UpperLogID
	} else {
		boundCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		var err error
		upper, err = CustomerExportLogUpperBound(boundCtx)
		cancel()
		if err != nil {
			return err
		}
	}
	cursor, err := newReportLogCursor(ctx, query, upper, policy.ReadOnlySource)
	if err != nil {
		return err
	}
	var logs []struct {
		Log           `gorm:"embedded"`
		GroupName     string
		TupleRevision int64
	}
	var facts []billingReconciliationLog
	var parsed []parsedBillingReconciliationLog
	for cursor.more(upper) {
		if err := cursor.pace(ctx); err != nil {
			return err
		}
		if policy.BeforeBatch != nil {
			if err := policy.BeforeBatch(ctx); err != nil {
				return err
			}
		}
		timeout := policy.BatchTimeout
		if timeout <= 0 {
			timeout = 5 * time.Second
		}
		clear(logs)
		logs = logs[:0]
		columns := "id, user_id, token_id, token_name, channel_id, model_name, type, created_at, prompt_tokens, completion_tokens, quota, content, other, request_id, upstream_request_id, is_stream, " + billingStatementGroupSelect()
		if policy.ReadOnlySource {
			columns += ", username, use_time"
		}
		if policy.ObserveLogRevision != nil && db.Dialector.Name() == "postgres" {
			columns += ", " + dailyReportTupleRevision + " AS tuple_revision"
		}
		var evidence billingStatementRefundEvidence
		err := executeDailyReportBatch(ctx, func(ctx context.Context) error {
			batchCtx, stop := context.WithTimeout(ctx, timeout)
			defer stop()
			if err := cursor.batch(query.Session(&gorm.Session{}).WithContext(batchCtx).Select(columns), upper).Find(&logs).Error; err != nil {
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
			if policy.ObserveLogRevision != nil {
				policy.ObserveLogRevision(log.TupleRevision)
			}
			evidence.apply(facts[i], &parsed[i])
			projectFrozenChargeReplay(facts[i], &parsed[i])
			if err := resolveCustomerOriginalReplay(ctx, facts[i], &parsed[i]); err != nil {
				return err
			}
			log.Log.Group = log.GroupName
			if err := consume(log.Log, facts[i], parsed[i]); err != nil {
				return err
			}
		}
		if policy.AfterBatch != nil {
			if err := policy.AfterBatch(len(logs)); err != nil {
				return err
			}
		}
		last := logs[len(logs)-1]
		cursor.id, cursor.createdAt = int64(last.Id), last.CreatedAt
	}
	return nil
}

// Customer settlement refunds reduce the local original-price base, without
// asserting anything about whether the provider refunded its usage or money.
func upstreamOriginalQuota(log billingReconciliationLog, parsed parsedBillingReconciliationLog) (decimal.Decimal, []string) {
	if parsed.billingMode == ArkCacheBillingMode {
		return decimal.Zero, []string{billingOriginalQuotaNotRecorded}
	}
	if original, ok := customerStatementOriginalQuota(log, parsed); ok {
		return original, nil
	}
	return decimal.Zero, statementOriginalUnavailableReasons(parsed)
}

func upstreamBillingLogFact(log Log, groupName string) billingReconciliationLog {
	return billingReconciliationLog{RequestId: log.RequestId, UserId: log.UserId, TokenId: log.TokenId, TokenName: log.TokenName, ChannelId: log.ChannelId, ModelName: log.ModelName, Type: log.Type, CreatedAt: log.CreatedAt, PromptTokens: log.PromptTokens, CompletionTokens: log.CompletionTokens, Quota: log.Quota, Content: log.Content, Other: log.Other, GroupName: groupName}
}

// UpstreamReferenceQuota quantizes one evidence row to the same quota unit as
// its restored original. Summaries sum these values without rounding again.
func UpstreamReferenceQuota(original, coefficient decimal.Decimal) decimal.Decimal {
	return original.Mul(coefficient).Round(0)
}
