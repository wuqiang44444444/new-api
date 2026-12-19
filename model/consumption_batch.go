package model

import (
	"context"
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/types"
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

func (p *consumptionPage) batch(h consumptionDay, job BatchJob, lines []BatchJobLine) {
	var frozen struct {
		Expr       json.RawMessage `json:"expr"`
		GroupRatio json.RawMessage `json:"group_ratio"`
		Contract   json.RawMessage `json:"contract_fact"`
		Connection json.RawMessage `json:"connection"`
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
		l.Customer = customerMeters{Calls: 1, Output: recordedTokens(line.OutputTokens)}
		l.Upstream = consumptionMeters{Calls: 1, Input: &line.InputTokens, Output: &line.OutputTokens}
		var calc billingexpr.Calculation
		_ = common.UnmarshalJsonStr(string(line.Calculation), &calc)
		if line.CachedTokens != 0 {
			l.Upstream.Read = &line.CachedTokens
		}
		l.GroupRatio = ratio
		f.applyContract(contract)
		f.applyCalculation(&calc)
		switch job.SettleState {
		case BatchSettleSettled:
			l.FinalQuota = common.GetPointer(int64(line.FinalQuota))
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
		var lines []BatchJobLine
		if err := db.Where("id IN ?", ids).Find(&lines).Error; err != nil {
			return err
		}
		byJob := map[string][]BatchJobLine{}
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
	})
	if err != nil || len(page.Rows)+len(page.Exceptions) == 0 {
		return err
	}
	return w.completePage(ctx, day, consumptionBatches, page.Rows, page.Exceptions)
}

func consumptionFromArk(cache ArkPrefixCache, hour *ArkPrefixCacheHour, delivered *Log) (*consumptionFact, error) {
	if cache.ID == "" || cache.UserID <= 0 || cache.TokenID <= 0 {
		return nil, errConsumptionEvidence
	}
	f := &consumptionFact{Model: cache.Model, Provider: cache.Endpoint, CustomerName: cache.Username, TokenName: cache.TokenName}
	l := &f.Line
	l.Group = consumptionGroup{UserID: cache.UserID, AppID: cache.TokenID, TokenID: cache.TokenID, ChannelID: cache.ChannelID}
	if hour == nil {
		f.Key = []any{"session", cache.ID}
		l.FinishedAt = cache.InferenceSettledAt
		l.FinalQuota = common.GetPointer(int64(cache.InferenceQuota))
		l.Customer = customerMeters{Calls: 1, Input: recordedTokens(int64(cache.InputTokens)), Read: recordedTokens(int64(cache.ReadTokens)), Output: recordedTokens(int64(cache.OutputTokens))}
		l.Upstream = consumptionMeters{Calls: 1, Input: common.GetPointer(int64(cache.InputTokens)), Read: common.GetPointer(int64(cache.ReadTokens)), Output: common.GetPointer(int64(cache.OutputTokens))}
		payload := cache.InferenceLog
		if delivered != nil {
			payload = delivered.Other
			l.SourceID = int64(delivered.Id)
		}
		var other map[string]json.RawMessage
		if common.UnmarshalJsonStr(payload, &other) == nil {
			f.readStatement(other)
		}
	} else {
		f.Key = []any{"storage", cache.ID, hour.HourStart}
		f.Expression = cache.StorageExpr
		l.FinishedAt, l.SourceID = hour.HourStart, hour.ID
		l.Customer.TokenHours = common.GetPointer(int64(hour.Tokens))
		l.Upstream.TokenHours = common.GetPointer(int64(hour.Tokens))
		if hour.SettledAt > 0 {
			l.FinalQuota = common.GetPointer(int64(hour.Quota))
		} else {
			l.Waiting = waitSettlement
		}
	}
	return f, nil
}
