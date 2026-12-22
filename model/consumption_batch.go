package model

import (
	"context"
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"gorm.io/gorm"
)

func batchFinishedAt(job BatchJob) int64 {
	var finished int64
	switch job.UpstreamStatus {
	case "completed":
		finished = job.CompletedAt
	case "cancelled":
		finished = job.CancelledAt
	case "failed":
		finished = job.FailedAt
	case "expired":
		finished = job.ExpiresAt
	}
	return finished
}

type consumptionBatchRow struct {
	BatchJobLine `gorm:"embedded"`
	QuotaMissing bool
}

const consumptionBatchColumns = "*, final_quota IS NULL AS quota_missing"

type consumptionSessionRow struct {
	ArkPrefixCache `gorm:"embedded"`
	QuotaMissing   bool
}

const consumptionSessionColumns = "*, inference_quota IS NULL AS quota_missing"

func (p *consumptionPage) batch(h consumptionDay, job BatchJob, lines []consumptionBatchRow) {
	var frozen struct {
		AdapterVersion string          `json:"adapter_version"`
		Expr           json.RawMessage `json:"expr"`
		GroupRatio     json.RawMessage `json:"group_ratio"`
		Contract       json.RawMessage `json:"contract_fact"`
		Connection     json.RawMessage `json:"connection"`
	}
	invalid := len(job.FrozenSnapshot) > 0 && common.UnmarshalJsonStr(string(job.FrozenSnapshot), &frozen) != nil
	expr := consumptionValue[string](frozen.Expr)
	ratio := consumptionValue[float64](frozen.GroupRatio)
	contract := consumptionValue[types.ContractBillingFact](frozen.Contract)
	connection := consumptionValue[BatchConnection](frozen.Connection)
	for _, line := range lines {
		if line.Status != "completed" {
			continue
		}
		if job.Id == "" || line.CustomId == "" || line.Id <= 0 {
			p.record(h, job.UserId, line.Id, job.Id, nil, errConsumptionEvidence)
			continue
		}
		f := consumptionFact{Key: []any{"batch", job.Id, line.CustomId}, Model: job.PublicModel, Provider: job.Deployment, ExpressionRecorded: invalid || (expr == nil && frozen.Expr != nil)}
		if expr != nil {
			f.Expression = *expr
		}
		if connection != nil {
			f.Address = connection.BaseURL
		}
		l := &f.Line
		l.Group = consumptionGroup{UserID: job.UserId, AppID: job.AppID, TokenID: job.TokenId, ChannelID: job.ChannelId}
		l.FinishedAt, l.SourceID = batchFinishedAt(job), line.Id
		// OutputTokens is passed unchanged. Input and cache are provider
		// counts, not separately persisted final p/cr values.
		l.Customer.Calls = 1
		l.Upstream = consumptionMeters{Calls: 1, Input: &line.InputTokens, Output: &line.OutputTokens}
		calc := readConsumptionSettlement([]byte(line.Calculation))
		if line.CachedTokens != 0 {
			l.Upstream.Read = &line.CachedTokens
		}
		l.GroupRatio = ratio
		f.applyContract(contract)
		f.Unit, l.ChargedImages = calc.unit, calc.images
		tokenContract := !invalid && frozen.AdapterVersion == "azure_batch_v1" && !calc.invalidUnit && f.Unit == ""
		if job.SettleState == BatchSettleSettled && (f.Unit == "token" || tokenContract) {
			l.Usage.PromptTokens = &line.InputTokens
			l.Usage.CompletionTokens = &line.OutputTokens
			if line.CachedTokens != 0 {
				l.Usage.CacheReadTokens = &line.CachedTokens
			}
			l.Customer.Output = recordedTokens(line.OutputTokens)
		}
		switch job.SettleState {
		case BatchSettleSettled:
			if !line.QuotaMissing {
				l.FinalQuota = common.GetPointer(int64(line.FinalQuota))
			}
			l.OriginalQuota = calc.original
		case BatchSettlePending, BatchSettleDebt, BatchSettleFailed:
			l.Waiting = waitSettlement
		}
		p.Rows = append(p.Rows, f)
	}
}

func (w consumptionWorker) refreshBatch(ctx context.Context, day int64, items []consumptionOpen) error {
	var page consumptionPage
	err := w.batch(ctx, 0, func(ctx context.Context) error {
		db := usageReportMainDB(ctx).WithContext(ctx)
		ids := make([]int64, 0, len(items))

		for _, item := range items {
			ids = append(ids, item.SourceID)
		}
		return readConsumptionBatchLines(db, day, ids, &page)
	})
	if err != nil || len(page.Rows)+len(page.Exceptions) == 0 {
		return err
	}
	return w.completePage(ctx, day, consumptionBatches, page.Rows, page.Exceptions)
}

func readConsumptionBatchLines(db *gorm.DB, day int64, ids []int64, page *consumptionPage) error {
	var lines []consumptionBatchRow
	if err := db.Model(&BatchJobLine{}).Select(consumptionBatchColumns).Where("id IN ?", ids).Find(&lines).Error; err != nil {
		return err
	}
	byJob := map[string][]consumptionBatchRow{}
	var refs []string
	for _, line := range lines {
		if byJob[line.JobId] == nil {
			refs = append(refs, line.JobId)
		}
		byJob[line.JobId] = append(byJob[line.JobId], line)
	}
	var jobs []BatchJob
	if err := db.Where("id IN ?", refs).Find(&jobs).Error; err != nil {
		return err
	}
	for _, job := range jobs {
		page.batch(consumptionDay{Day: day, Source: consumptionBatches}, job, byJob[job.Id])
	}
	return nil
}

func consumptionFromArk(cache ArkPrefixCache, hour *ArkPrefixCacheHour, delivered *Log, quotaMissing bool) (*consumptionFact, error) {
	if cache.ID == "" || cache.UserID <= 0 || cache.TokenID <= 0 {
		return nil, errConsumptionEvidence
	}
	f := &consumptionFact{Model: cache.Model, Provider: cache.Endpoint, CustomerName: cache.Username, TokenName: cache.TokenName}
	l := &f.Line
	l.Group = consumptionGroup{UserID: cache.UserID, AppID: cache.TokenID, TokenID: cache.TokenID, ChannelID: cache.ChannelID}
	if hour == nil {
		f.Key = []any{"session", cache.ID}
		l.FinishedAt = cache.InferenceSettledAt
		if !quotaMissing {
			l.FinalQuota = common.GetPointer(int64(cache.InferenceQuota))
		}
		l.Customer.Calls = 1
		l.Upstream = consumptionMeters{Calls: 1, Input: common.GetPointer(int64(cache.InputTokens)), Read: common.GetPointer(int64(cache.ReadTokens)), Output: common.GetPointer(int64(cache.OutputTokens))}
		payload := cache.InferenceLog
		if payload == "" && delivered != nil {
			payload = delivered.Other
			l.SourceID = int64(delivered.Id)
		}
		var other map[string]json.RawMessage
		if common.UnmarshalJsonStr(payload, &other) == nil {
			var admin map[string]json.RawMessage
			_ = common.Unmarshal(other["admin_info"], &admin)
			l.OriginalQuota = consumptionValue[int64](admin[StatementOriginalQuotaLogKey])
			if f.readStatement(other) {
				l.Usage.PromptTokens = common.GetPointer(int64(cache.InputTokens))
				l.Usage.CompletionTokens = common.GetPointer(int64(cache.OutputTokens))
				l.Usage.CacheReadTokens = common.GetPointer(int64(cache.ReadTokens))
			}
		}
	} else {
		f.Key = []any{"storage", cache.ID, hour.HourStart}
		f.Expression = cache.StorageExpr
		l.FinishedAt, l.SourceID = hour.HourStart, hour.ID

		l.Upstream.TokenHours = common.GetPointer(int64(hour.Tokens))
		if hour.SettledAt > 0 {
			if !quotaMissing {
				l.FinalQuota = common.GetPointer(int64(hour.Quota))
			}
			l.Customer.TokenHours = common.GetPointer(int64(hour.Tokens))
		} else if cache.FundsClosedAt > 0 {
			// Keep the identity so an existing reservation can be released.
			f.SkipCharge = true
		} else {
			l.Waiting = waitSettlement
		}
	}
	return f, nil
}
