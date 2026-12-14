package model

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const dailyReportWorkerReuseWindow = 48 * time.Hour

// DailyReportStagesReady checks candidates for one rebuild date in scope order.
// PostgreSQL candidates at the same upper boundary share a coverage snapshot.
// Publication still samples its own boundary and rechecks every projection.
func DailyReportStagesReady(ctx context.Context, scopes []DailyReportScope, requestedAt int64) ([]bool, error) {
	db := usageReportMainDB(ctx).WithContext(ctx)
	ready := make([]bool, len(scopes))
	stages := make([]dailyReportStage, 0, len(scopes))
	positions := make([]int, 0, len(scopes))
	keep := 2 * time.Hour
	if lowPriorityDailyReport(ctx) {
		keep = dailyReportWorkerReuseWindow
	}
	for i, scope := range scopes {
		var stage dailyReportStage
		err := db.Where("start = ? AND kind = ?", scope.Start, scope.Kind).Take(&stage).Error
		if _, retained := rechecksFor(ctx, scope.Start)[scope]; retained {
			if err == nil {
				err = discardDailyReportStage(ctx, db, stage)
			}
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, err
			}
			ready[i] = true
			continue
		}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		expired := time.Since(time.Unix(stage.AsOf, 0)) > keep
		superseded := !stage.matchesRequest(requestedAt) || (!stage.unfinished() && stage.CopyingReleaseVersion != stage.buildRevision())
		if stage.unfinished() {
			expired = stage.Kind != DailyReportBilling && common.GetTimestamp()-stage.AsOf >= 8*billingReportDaySeconds
		}
		if !dailyReportStageVersionCurrent(stage) || stage.AsOf < stage.Start+billingReportDaySeconds+dailyReportCloseDelay || (expired && !stage.replayableBillingCheckpoint(ctx)) || superseded {
			if err := discardDailyReportStage(ctx, db, stage); err != nil {
				return nil, err
			}
			continue
		}
		// Expired completed checkpoints must replay the projected lines,
		// including cross-period references, before publication.
		if !stage.unfinished() && !expired {
			stages = append(stages, stage)
			positions = append(positions, i)
		}
	}
	if len(stages) == 0 {
		return ready, nil
	}
	checks, err := readDailyReportStageLogChecks(withDailyReportPhase(ctx, "candidate_reuse"), stages)
	if err != nil {
		return nil, err
	}
	for i, stage := range stages {
		err := checkDailyReportStageSource(stage, checks[i])
		if err == nil {
			err = checkDailyReportStageDependencies(ctx, stage)
		}
		switch {
		case err == nil, errors.Is(err, errDailyReportCoverageDecreased):
			// The publisher owns the decision to preserve a related date.
			ready[positions[i]] = true
		case errors.Is(err, errDailyReportSourceChanged):
			if err := discardDailyReportStage(ctx, db, stage); err != nil {
				return nil, err
			}
		default:
			return nil, err
		}
	}
	return ready, nil
}

func discardDailyReportStage(ctx context.Context, db *gorm.DB, stage dailyReportStage) error {
	discard := func(tx *gorm.DB) error { return tx.Where("generation = ?", stage.Generation).Delete(&stage).Error }
	if run, ok := ctx.Value(dailyReportRunObservationKey{}).(dailyReportRunObservation); ok {
		return dailyReportStageTransaction(ctx, db, run.taskID, run.runnerID, discard)
	}
	return discard(db)
}
