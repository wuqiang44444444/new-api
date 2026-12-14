package model

import (
	"context"
	"crypto/sha256"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// A source row count cannot detect replacement of a known customer original
// with a missing value. Compare the pinned generations before their pointer
// changes. Existing source and lease checks still govern publication.
func verifyCustomerOriginalCoverage(ctx context.Context, stage dailyReportStage, taskID, runnerID string) (int64, error) {
	ctx = withDailyReportBatchScope(withDailyReportPhase(ctx, "funding_comparison"), stage.Start, stage.Kind)
	db := usageReportMainDB(ctx)
	previous, candidate := stage.Previous, stage.Generation
	var prior, next billingReportGeneration
	if err := executeDailyReportBatch(ctx, func(ctx context.Context) error {
		read, cancel := context.WithTimeout(ctx, dailyReportBatchTimeout(ctx))
		defer cancel()
		projections := db.WithContext(read).Select("original_replay_version", "detail_projection_version").Session(&gorm.Session{})
		if err := projections.Where("id=?", previous).Take(&prior).Error; err != nil {
			return err
		}
		return projections.Where("id=?", candidate).Take(&next).Error
	}); err != nil {
		return 0, err
	}
	allowReplayCorrection := prior.OriginalReplayVersion < next.OriginalReplayVersion && prior.DetailProjectionVersion == next.DetailProjectionVersion
	columns := []string{"source_id", "customer_charge", "log_type", "user_id", "token_id", "channel_id", "created_at", "customer_model", "fund_group", "request_id", "customer"}
	// Both completed projections are immutable. A new candidate, comparison
	// rule, selected request or source boundary invalidates all saved progress.
	binding, err := common.Marshal([]any{1, previous, candidate, *stage.RequestRevision, stage.UpperLogID, stage.SourceRows, stage.SourceRevision, stage.Dependencies,
		prior.OriginalReplayVersion, prior.DetailProjectionVersion, next.OriginalReplayVersion, next.DetailProjectionVersion})
	if err != nil {
		return 0, err
	}
	key := fmt.Sprintf("%x", sha256.Sum256(binding))
	var cursor, matchedRows int64
	if stage.ComparisonKey == key {
		cursor, matchedRows = stage.ComparisonAfter, stage.ComparisonRows
	}
	started := time.Now()
	resumedRows := matchedRows
	defer func() { logDailyReportPhase(ctx, stage.Start, "funding_comparison", started, matchedRows-resumedRows) }()
	savedRows := matchedRows
	size := dailyReportReadBatchSize(ctx, 500)
	var pacing reportLogCursor
	for {
		if err := pacing.pace(ctx); err != nil {
			return 0, err
		}
		if err := usageReportBeforeBatch(ctx); err != nil {
			return 0, err
		}
		var prior []billingReportLine
		var next []billingReportLine
		err := executeDailyReportBatch(ctx, func(ctx context.Context) error {
			batch, cancel := context.WithTimeout(ctx, dailyReportBatchTimeout(ctx))
			defer cancel()
			err := billingLinesForDay(db.WithContext(batch), stage.Start).Select(columns).
				Where("generation = ? AND source_id > ?", previous, cursor).
				Order("source_id").Limit(size).Find(&prior).Error
			if err != nil || len(prior) == 0 {
				return err
			}
			cursor = prior[len(prior)-1].SourceID
			sourceIDs := make([]int64, len(prior))
			for i := range prior {
				sourceIDs[i] = prior[i].SourceID
			}
			return billingLinesForDay(db.WithContext(batch), stage.Start).Select(columns).
				Where("generation = ? AND source_id IN ?", candidate, sourceIDs).
				Order("source_id").Find(&next).Error
		})
		if err != nil {
			return 0, err
		}
		if len(prior) == 0 {
			return matchedRows, nil
		}
		if len(next) != len(prior) {
			return 0, errDailyReportCoverageDecreased
		}
		for i, old := range prior {
			if err := checkOriginalLineCoverage(old, &next[i], allowReplayCorrection); err != nil {
				return 0, err
			}
		}
		matchedRows += int64(len(prior))
		if lowPriorityDailyReport(ctx) && (savedRows == 0 || matchedRows-savedRows >= 2048 || len(prior) < size) {
			if err := beforeDailyReportWrite(ctx, 1); err != nil {
				return 0, err
			}
			err := executeObservedDailyReportBatch(ctx, dailyReportBatchTimeout(ctx), func(batch context.Context) error {
				return dailyReportStageTransaction(batch, db, taskID, runnerID, func(tx *gorm.DB) error {
					changed := tx.Model(&dailyReportStage{}).Where("generation = ? AND previous = ? AND request_generation = ? AND request_revision = ?", candidate, previous, candidate, *stage.RequestRevision).
						Updates(map[string]any{"comparison_key": key, "comparison_after": cursor, "comparison_rows": matchedRows})
					if changed.Error != nil {
						return changed.Error
					}
					if changed.RowsAffected != 1 {
						return errDailyReportSourceChanged
					}
					return nil
				})
			})
			if err != nil {
				return 0, err
			}
			savedRows = matchedRows
		}
		if len(prior) < size {
			return matchedRows, nil
		}
	}
}

// Apply the exact publication veto during comparison, before allocating
// a new generation. Versioned corrections retain the original exception.
func checkOriginalLineCoverage(old billingReportLine, current *billingReportLine, allowReplayCorrection bool) error {
	if current.SourceID != old.SourceID ||
		current.UserID != old.UserID || current.LogType != old.LogType ||
		current.TokenID != old.TokenID || current.ChannelID != old.ChannelID || current.CreatedAt != old.CreatedAt ||
		current.CustomerModel != old.CustomerModel || current.FundGroup != old.FundGroup {
		return errDailyReportCoverageDecreased
	}
	if current.CustomerCharge != old.CustomerCharge {
		return errDailyReportCoverageDecreased
	}
	if old.RequestID != "" && current.RequestID != old.RequestID {
		return errDailyReportCoverageDecreased
	}
	if old.Customer == "" || current.Customer == old.Customer {
		return nil
	}
	detail, err := old.customerDetail()
	if err != nil {
		return err
	}
	if detail.Export.HasStatementInputTokenUsage() || detail.Export.RecordedOriginal != "" {
		current, err := current.customerDetail()
		if err != nil {
			return err
		}
		if detail.Export.HasStatementInputTokenUsage() && !statementPreservesInputUsage(detail.Export, current.Export) {
			return errDailyReportCoverageDecreased
		}
		if detail.Export.RecordedOriginal != "" && current.Export.RecordedOriginal != detail.Export.RecordedOriginal {
			// A versioned replay may correct a previously derived
			// amount with new proof, or record a quality reason when
			// historical inputs are incomplete. Settlement evidence
			// remains authoritative.
			wasReplay := detail.Export.OriginalSource == customerOriginalReplayed ||
				detail.Export.OriginalSource == customerOriginalUniqueSettlement
			if !allowReplayCorrection || !wasReplay {
				return errDailyReportCoverageDecreased
			}
		}
	}
	return nil
}
