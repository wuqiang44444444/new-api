package model

import (
	"context"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Freeze the checked input split for a copied historical line. Its original
// log may add evidence. Its copied amount and identity remain the baseline.
func refreshHistoricalBillingInput(ctx context.Context, db *gorm.DB, stage *dailyReportStage, taskID, runnerID string) error {
	size := dailyReportReadBatchSize(ctx, 100)
	for {
		if err := usageReportBeforeBatch(ctx); err != nil {
			return err
		}
		var lines []billingReportLine
		read, cancel := withDailyReportReadDeadline(ctx)
		err := billingLinesForDay(db.WithContext(read), stage.Start).Select("source_id", "user_id", "token_id", "channel_id", "created_at", "request_id", "customer_charge", "customer").
			Where("generation = ? AND source_id > ? AND log_type = ? AND customer <> ?",
				stage.Generation, stage.HistoricalInputAfter, LogTypeConsume, "").
			Order("source_id").Limit(size).Find(&lines).Error
		cancel()
		if err != nil || len(lines) == 0 {
			return err
		}
		byID := make(map[int64]Log)
		if stage.SourceRows > 0 {
			ids := make([]int64, 0, len(lines))
			for _, line := range lines {
				ids = append(ids, line.SourceID)
			}
			var logs []Log
			read, cancel = withDailyReportReadDeadline(ctx)
			err = dailyReportLogQuery(read, stage.Start, stage.Start+billingReportDaySeconds, stage.UpperLogID, []int{LogTypeConsume}).
				Select("id", "user_id", "token_id", "channel_id", "created_at", "request_id", "prompt_tokens", "completion_tokens", "quota", "other").
				Where("id IN ?", ids).Find(&logs).Error
			cancel()
			if err != nil {
				return err
			}
			for _, log := range logs {
				byID[int64(log.Id)] = log
			}
		}
		changed := make(map[int64]BillingStatementJSON)
		for _, line := range lines {
			var detail billingReportCustomerLine
			if err := common.UnmarshalJsonStr(string(line.Customer), &detail); err != nil {
				return err
			}
			if !detail.Export.HasStatementInputTokenUsage() {
				continue
			}
			prior := detail.Export.CustomerInputTokenBreakdown
			log, retained := byID[line.SourceID]
			if retained && log.UserId == line.UserID && log.TokenId == line.TokenID && log.ChannelId == line.ChannelID &&
				log.CreatedAt == line.CreatedAt && log.RequestId == line.RequestID && int64(log.Quota) == line.CustomerCharge &&
				detail.RecordedInput == int64(log.PromptTokens) && detail.Export.OutputTokens == int64(log.CompletionTokens) {
				var other map[string]any
				if common.UnmarshalJsonStr(log.Other, &other) == nil {
					detail.Export.CustomerInputTokenBreakdown = nil
					detail.Export.FreezeStatementInputTokens(other, detail.RecordedInput)
				}
			}
			if detail.Export.CustomerInputTokenBreakdown == nil {
				// A price-only fallback remains available to the old pinned
				// artifact. The new snapshot freezes the absence of evidence.
				detail.Export.CustomerInputTokenBreakdown = &CustomerInputTokenBreakdown{}
			}
			next := detail.Export.CustomerInputTokenBreakdown
			if prior != nil {
				if prior.InputTextTokens != nil && next.InputTextTokens != nil && !equalImageUsageCount(prior.InputTextTokens, next.InputTextTokens) ||
					prior.InputImageTokens != nil && next.InputImageTokens != nil && !equalImageUsageCount(prior.InputImageTokens, next.InputImageTokens) {
					return errDailyReportCoverageDecreased
				}
				if prior.InputTextTokens != nil {
					next.InputTextTokens = prior.InputTextTokens
				}
				if prior.InputImageTokens != nil {
					next.InputImageTokens = prior.InputImageTokens
				}
				if prior.InputTextTokens == next.InputTextTokens && prior.InputImageTokens == next.InputImageTokens {
					continue
				}
			} else if next.InputTextTokens == nil && next.InputImageTokens == nil {
				// Lines without positive price-only evidence already read as
				// unknown in both versions and can be copied as-is.
				priced := detail.Export.frozenImagePricingTokens().InputImageTokens
				if priced == nil || *priced == 0 {
					continue
				}
			}
			if next.InputTextTokens != nil && next.InputImageTokens != nil && !detail.Export.InputTokensUnavailable &&
				*next.InputTextTokens+*next.InputImageTokens > detail.Export.InputTokens {
				continue
			}
			raw, err := common.Marshal(detail)
			if err != nil {
				return err
			}
			if BillingStatementJSON(raw) != line.Customer {
				changed[line.SourceID] = BillingStatementJSON(raw)
			}
		}
		after := lines[len(lines)-1].SourceID
		if err := beforeDailyReportWrite(ctx, len(changed)+1); err != nil {
			return err
		}
		if err := dailyReportStageTransaction(ctx, db, taskID, runnerID, func(tx *gorm.DB) error {
			updated := tx.Model(&dailyReportStage{}).Where("generation = ? AND copying_generation = ? AND COALESCE(historical_input_after, 0) = ?",
				stage.Generation, stage.Generation, stage.HistoricalInputAfter).Update("historical_input_after", after)
			if updated.Error != nil {
				return updated.Error
			}
			if updated.RowsAffected != 1 {
				return errDailyReportSourceChanged
			}
			for id, value := range changed {
				if err := billingLinesForDay(tx, stage.Start).Model(&billingReportLine{}).Where("generation = ? AND source_id = ?", stage.Generation, id).Update("customer", value).Error; err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
		stage.HistoricalInputAfter = after
		if len(lines) < size {
			return nil
		}
	}
}
