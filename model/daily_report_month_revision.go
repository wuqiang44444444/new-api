package model

import (
	"context"
	"time"

	"gorm.io/gorm"
)

type dailyReportMonthMarkers struct {
	Total, RevisionUnverified int64
}

// Refresh the completeness warning for parked candidates before releasing
// either projection. A month fence can qualify an upgrade but stays in force
// for formal statements.
func checkDailyReportPublicationCompleteness(ctx context.Context, db *gorm.DB, stages []dailyReportStage, checks []dailyReportStageLogCheck, originalMatchedRows []int64) ([]bool, error) {
	allowed := make([]bool, len(stages))
	months := make(map[int64]dailyReportMonthMarkers)
	var staleGenerations []string
	var cleanupCutoff int64
	loadedCleanup := false
	for i := range stages {
		stage := &stages[i]
		if stage.HistoricalSource != "" {
			continue
		}
		month := naturalMonthStartAt(stage.Start)
		markers, loadedMonth := months[month]
		if !loadedCleanup || !loadedMonth {
			if err := usageReportBeforeBatch(ctx); err != nil {
				return nil, err
			}
			err := executeDailyReportBatch(ctx, func(ctx context.Context) error {
				readCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
				defer cancel()
				if !loadedCleanup {
					cutoff, err := dailyReportLogCleanupCutoff(readCtx, db)
					if err != nil {
						return err
					}
					cleanupCutoff, loadedCleanup = cutoff, true
				}
				if !loadedMonth && billingRetentionReadable() {
					return db.WithContext(readCtx).Model(&BillingStatementRetention{}).
						Where("period_start IN ? AND status = ?", []int64{0, month}, BillingStatementRetentionPartial).
						Select("COUNT(*) AS total, COUNT(CASE WHEN detail = ? THEN 1 END) AS revision_unverified", billingStatementSourceRevisionUnavailable).
						Scan(&markers).Error
				}
				return nil
			})
			if err != nil {
				return nil, err
			}
			months[month] = markers
		}
		stage.monthPartial = markers.Total > 0 || pendingReportLogFailure(month)
		if stage.restoration != nil {
			if (stage.monthPartial && !stage.restoration.partial) || cleanupCutoff != stage.restoration.cutoff {
				return nil, errDailyReportSourceChanged
			}
			stage.Incomplete = stage.restoration.partial
			continue
		}
		cleaned := cleanupCutoff > stage.Start
		// A usage day rebuilt from retained cross-day deliveries can fully cover
		// its old zero-log boundary even when cleanup overlaps its calendar date.
		cleanupAffectsCoverage := cleaned && (stage.Kind != DailyReportUsage || stage.SourceRows > 0 || stage.Previous == "")
		incomplete := cleanupAffectsCoverage || stage.monthPartial
		if stage.Incomplete && !incomplete && stage.SourceRows > 0 {
			// Rebuild using fresh evidence before withdrawing a frozen warning.
			staleGenerations = append(staleGenerations, stage.Generation)
			continue
		}
		stage.Incomplete = stage.Incomplete || incomplete
		check := checks[i]
		allowed[i] = !cleaned && markers.Total > 0 && markers.Total == markers.RevisionUnverified &&
			check.previous.monthRevisionUpgrade && check.previousRows == check.previous.rows &&
			(stage.Kind != DailyReportBilling || originalMatchedRows[i] == check.previous.rows)
	}
	if len(staleGenerations) != 0 {
		if err := beforeDailyReportWrite(ctx, len(staleGenerations)); err != nil {
			return nil, err
		}
		err := executeDailyReportBatch(ctx, func(ctx context.Context) error {
			write, cancel := context.WithTimeout(ctx, dailyReportBatchTimeout(ctx))
			defer cancel()
			return db.WithContext(write).Where("generation IN ?", staleGenerations).Delete(&dailyReportStage{}).Error
		})
		if err != nil {
			return nil, err
		}
		return nil, errDailyReportSourceChanged
	}
	return allowed, nil
}
