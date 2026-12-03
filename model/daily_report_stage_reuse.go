package model

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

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
		keep = 48 * time.Hour
	}
	for i, scope := range scopes {
		var stage dailyReportStage
		err := db.Where("start = ? AND kind = ?", scope.Start, scope.Kind).Take(&stage).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		expired := time.Since(time.Unix(stage.AsOf, 0)) > keep
		superseded := (requestedAt > 0 && stage.AsOf <= requestedAt/int64(time.Second)) ||
			stage.CopyingReleaseVersion != stage.buildRevision()
		if stage.unfinished() {
			expired = common.GetTimestamp()-stage.AsOf >= 8*billingReportDaySeconds
			superseded = requestedAt > stage.CopyingStartedAt
		}
		if !dailyReportStageVersionCurrent(stage) || stage.AsOf < stage.Start+billingReportDaySeconds+dailyReportCloseDelay || expired || superseded {
			if err := db.Where("generation = ?", stage.Generation).Delete(&stage).Error; err != nil {
				return nil, err
			}
			continue
		}
		if !stage.unfinished() {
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
			if err := db.Where("generation = ?", stage.Generation).Delete(&stage).Error; err != nil {
				return nil, err
			}
		default:
			return nil, err
		}
	}
	return ready, nil
}
