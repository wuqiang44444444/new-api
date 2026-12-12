package model

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type DailyReportScope struct {
	Start int64
	Kind  string
}

type dailyReportStage struct {
	OriginalReplayVersion   int
	DetailProjectionVersion int
	UsageMeterVersion       int
	Start                   int64  `gorm:"primaryKey;autoIncrement:false"`
	Kind                    string `gorm:"primaryKey;size:12"`
	Generation              string `gorm:"size:32;index"`
	RequestRevision         *int64
	RequestGeneration       *string `gorm:"size:32"`
	Previous                string  `gorm:"size:32"`
	AsOf                    int64
	UpperLogID              int64
	SourceRows              int64
	SourceRevision          string
	Dependencies            string
	IssueRows               *int64
	IssueRowsGeneration     string `gorm:"size:32"`
	Incomplete              bool
	RankReady               bool

	HistoricalSource       string `gorm:"size:24"`
	HistoricalMeterVersion int
	CopyingGeneration      string `gorm:"size:32"`
	CopyingStartedAt       int64
	CopyingReleaseVersion  int
	HistoricalCopiesDone   bool
	HistoricalInputAfter   int64
	BillingBuildVersion    int
	BillingBuildRows       int64
	BillingBuildDigest     string `gorm:"size:64"`
	BillingBuildSummaries  bool
	ComparisonKey          string `gorm:"size:64"`
	ComparisonAfter        int64
	ComparisonRows         int64
}

func (stage dailyReportStage) copyingHistory() bool {
	return stage.unfinished() && stage.BillingBuildVersion == 0
}

func (stage dailyReportStage) unfinished() bool {
	return stage.Generation != "" && stage.CopyingGeneration == stage.Generation
}

type dailyReportStageKey struct{}
type dailyReportRevisionsKey struct{}

// WithDailyReportRebuildRevisions carries the scheduler's exact per-date selection
// through both fresh builds and checkpoint takeover.
func WithDailyReportRebuildRevisions(ctx context.Context, revisions map[int64]DailyReportRebuildRevision) context.Context {
	return context.WithValue(ctx, dailyReportRevisionsKey{}, revisions)
}

func dailyReportRequestRevision(ctx context.Context, start int64) int64 {
	revisions, _ := ctx.Value(dailyReportRevisionsKey{}).(map[int64]DailyReportRebuildRevision)
	return revisions[start].RequestedAt
}

func (stage dailyReportStage) matchesRequest(revision int64) bool {
	return stage.RequestGeneration != nil && *stage.RequestGeneration == stage.Generation &&
		stage.RequestRevision != nil && *stage.RequestRevision == revision
}

// Stored only on unpublished candidates. The published meter and projection
// versions remain independent of revisions to the worker's build rules.
func (stage dailyReportStage) buildRevision() int {
	if stage.Kind == DailyReportUsage {
		return 2
	}
	return 1
}

func StageDailyReport(ctx context.Context) context.Context {
	return context.WithValue(ctx, dailyReportStageKey{}, true)
}

func dailyReportStageOnly(ctx context.Context) bool {
	staged, _ := ctx.Value(dailyReportStageKey{}).(bool)
	return staged
}

// Save a completed projection independently of its publication. The shared
// worker can resume the other projections without rescanning this one.
func saveDailyReportStage(ctx context.Context, db *gorm.DB, stage dailyReportStage, taskID, runnerID string) error {
	if err := loadDailyReportIssueRows(ctx, &stage); err != nil {
		return err
	}
	stage.CopyingGeneration = ""
	stage.CopyingStartedAt = 0
	stage.CopyingReleaseVersion = stage.buildRevision()
	stage.HistoricalCopiesDone = false
	if err := persistDailyReportStage(ctx, db, stage, taskID, runnerID, nil); err != nil {
		return err
	}
	if dailyReportStageOnly(ctx) {
		return nil
	}
	return PublishDailyReportStages(ctx, []DailyReportScope{{Start: stage.Start, Kind: stage.Kind}}, taskID, runnerID)
}

func persistDailyReportStage(ctx context.Context, db *gorm.DB, stage dailyReportStage, taskID, runnerID string, initialize any) error {
	if err := usageReportBeforeBatch(ctx); err != nil {
		return err
	}
	revision := dailyReportRequestRevision(ctx, stage.Start)
	stage.RequestRevision, stage.RequestGeneration = &revision, &stage.Generation
	if stage.unfinished() {
		// A worker without checkpoint support must reject an unfinished
		// stage even if it can take over the lease after a rollback.
		if stage.copyingHistory() {
			stage.CopyingReleaseVersion = dailyReportReleaseVersion(stage.Kind)<<8 | stage.buildRevision()
		}
		stage.OriginalReplayVersion, stage.DetailProjectionVersion, stage.UsageMeterVersion = 0, 0, 0
	}
	return dailyReportStageTransaction(ctx, db, taskID, runnerID, func(tx *gorm.DB) error {
		if initialize != nil {
			if err := tx.Create(initialize).Error; err != nil {
				return err
			}
		}
		return tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "start"}, {Name: "kind"}}, UpdateAll: true,
		}).Create(&stage).Error
	})
}

func dailyReportStageTransaction(ctx context.Context, db *gorm.DB, taskID, runnerID string, write func(*gorm.DB) error) error {
	writeCtx, cancel := context.WithTimeout(ctx, dailyReportBatchTimeout(ctx))
	defer cancel()
	return db.WithContext(writeCtx).Transaction(func(tx *gorm.DB) error {
		var lease SystemTaskLock
		if err := lockForUpdate(tx).Where("type = ? AND task_id = ? AND locked_by = ? AND locked_until >= ?",
			UsageReportTaskType, taskID, runnerID, common.GetTimestamp()).Take(&lease).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrSystemTaskLockLost
			}
			return err
		}
		return write(tx)
	})
}

func GetDailyReportStage(ctx context.Context, scope DailyReportScope, requestedAt int64) (bool, error) {
	ready, err := DailyReportStagesReady(ctx, []DailyReportScope{scope}, requestedAt)
	return err == nil && ready[0], err
}

func dailyReportStageVersionCurrent(stage dailyReportStage) bool {
	if stage.unfinished() && stage.BillingBuildVersion != 0 {
		return stage.Kind == DailyReportBilling && stage.BillingBuildVersion == billingReportCheckpointVersion
	}
	if stage.unfinished() {
		return stage.CopyingReleaseVersion == dailyReportReleaseVersion(stage.Kind)<<8|stage.buildRevision()
	}
	if stage.Kind == DailyReportUsage {
		return stage.UsageMeterVersion == usageReportMeterVersion
	}
	return stage.OriginalReplayVersion == CustomerOriginalReplayVersion &&
		stage.DetailProjectionVersion == CustomerBillingDetailProjectionVersion
}

func checkDailyReportStageSource(stage dailyReportStage, logCheck dailyReportStageLogCheck) error {
	if logCheck.current.Rows != stage.SourceRows || logCheck.current.Revision != stage.SourceRevision {
		return errDailyReportSourceChanged
	}
	if logCheck.previousRows < logCheck.previous.rows {
		return errDailyReportCoverageDecreased
	}
	return nil
}

func checkDailyReportStageDependencies(ctx context.Context, stage dailyReportStage) error {
	dependencies, err := dailyReportDependencies(ctx, stage.Start, stage.Kind)
	if err != nil {
		return err
	}
	if dependencies != stage.Dependencies {
		return errDailyReportSourceChanged
	}
	return nil
}

// Compare against the previous boundary as well. New inserts above that
// boundary can otherwise hide deletion of older facts while totals look full.
func previousDailyReportBoundary(ctx context.Context, stage dailyReportStage) (dailyReportPreviousBoundary, error) {
	if stage.Previous == "" {
		return dailyReportPreviousBoundary{}, nil
	}
	db := usageReportMainDB(ctx).WithContext(ctx)
	var old struct {
		UpperLogID, SourceRows, AsOf int64
		HistoricalSource             string
		Incomplete                   bool
		MeterVersion                 int
		OriginalReplayVersion        int
		DetailProjectionVersion      int
	}
	var err error
	if stage.Kind == DailyReportUsage {
		err = db.Model(&usageReportDay{}).Select("upper_log_id, source_rows, historical_source, as_of, incomplete, meter_version").
			Where("start = ? AND generation = ?", stage.Start, stage.Previous).Take(&old).Error
	} else {
		err = db.Model(&billingReportGeneration{}).Select("upper_log_id, ? AS source_rows, historical_source, as_of, incomplete, original_replay_version, detail_projection_version",
			clause.Column{Name: "rows"}).
			Where("id = ?", stage.Previous).Take(&old).Error
	}
	if err != nil {
		return dailyReportPreviousBoundary{}, err
	}
	versionUpgrade := old.OriginalReplayVersion < stage.OriginalReplayVersion || old.DetailProjectionVersion < stage.DetailProjectionVersion
	if stage.Kind == DailyReportUsage {
		// These upgrades replay the old log boundary and verify retained usage before staging.
		versionUpgrade = old.MeterVersion >= usageReportBeforeImageRefundGrouping && old.MeterVersion < stage.UsageMeterVersion
	}
	closedAt := stage.Start + billingReportDaySeconds + dailyReportCloseDelay
	monthRevisionUpgrade := versionUpgrade && !old.Incomplete && old.HistoricalSource == "" &&
		old.AsOf >= closedAt && stage.AsOf >= closedAt
	// Incomplete upgrades need the old boundary witness even if the global upper
	// ID is unchanged. Late rows above the old boundary can add to the day's total.
	if stage.HistoricalSource != "" || old.SourceRows == 0 || old.UpperLogID == 0 ||
		(old.HistoricalSource == "" && (stage.SourceRows < old.SourceRows || stage.UpperLogID < old.UpperLogID ||
			(stage.UpperLogID == old.UpperLogID && !monthRevisionUpgrade))) {
		return dailyReportPreviousBoundary{}, nil
	}
	return dailyReportPreviousBoundary{upper: old.UpperLogID, rows: old.SourceRows, monthRevisionUpgrade: monthRevisionUpgrade}, nil
}

// PublishDailyReportStages changes the complete set of public references in
// one short transaction. Source checks finish before taking the report lease.
func PublishDailyReportStages(ctx context.Context, scopes []DailyReportScope, taskID, runnerID string) error {
	return publishDailyReportStages(ctx, scopes, taskID, runnerID, 0, nil)
}

// PublishScheduledDailyReport preserves a related historical head on verified
// coverage loss, marking it for review in the same commit as the other heads.
func PublishScheduledDailyReport(ctx context.Context, scopes []DailyReportScope, taskID, runnerID string, start int64, revisions map[int64]DailyReportRebuildRevision) error {
	return publishDailyReportStages(ctx, scopes, taskID, runnerID, start, revisions)
}

func publishDailyReportStages(ctx context.Context, scopes []DailyReportScope, taskID, runnerID string, primaryStart int64, revisions map[int64]DailyReportRebuildRevision) error {
	if BillingStatementsPaused() {
		return ErrBillingStatementMaintenanceActive
	}
	db := usageReportMainDB(ctx).WithContext(ctx)
	stages := make([]dailyReportStage, 0, len(scopes))
	coverageLost := make(map[DailyReportScope]bool)
	canPreserve := func(stage dailyReportStage, err error) bool {
		return primaryStart > 0 && stage.Start < primaryStart && stage.Previous != "" &&
			errors.Is(err, errDailyReportCoverageDecreased)
	}
	for _, scope := range scopes {
		var stage dailyReportStage
		if err := usageReportBeforeBatch(ctx); err != nil {
			return err
		}
		readCtx, cancel := context.WithTimeout(ctx, dailyReportBatchTimeout(ctx))
		err := db.WithContext(readCtx).Where("start = ? AND kind = ?", scope.Start, scope.Kind).Take(&stage).Error
		cancel()
		if err != nil {
			return err
		}
		stages = append(stages, stage)
	}
	approval := revisions[primaryStart]
	approvedScopePresent := approval.RepairKind == ""
	originalChecks := make([]error, len(stages))
	originalMatchedRows := make([]int64, len(stages))
	for i := range stages {
		stage := &stages[i]
		if !stage.matchesRequest(revisions[stage.Start].RequestedAt) || stage.unfinished() || !dailyReportStageVersionCurrent(*stage) {
			return errDailyReportSourceChanged
		}
		if stage.Start == primaryStart && stage.Kind == approval.RepairKind {
			if stage.Previous != approval.ExpectedGeneration {
				return errDailyReportSourceChanged
			}
			approvedScopePresent = true
		}
		// Stage reuse only establishes that the candidate is worth retaining.
		// Finish the immutable checks before sampling volatile source coverage.
		if stage.Kind == DailyReportBilling && stage.Previous != "" {
			originalMatchedRows[i], originalChecks[i] = verifyCustomerOriginalCoverage(ctx, *stage, taskID, runnerID)
			if err := originalChecks[i]; err != nil && !errors.Is(err, errDailyReportCoverageDecreased) {
				return err
			}
		}
		if originalChecks[i] == nil {
			if err := loadDailyReportIssueRows(ctx, stage); err != nil {
				return err
			}
		}
	}
	if !approvedScopePresent {
		return errDailyReportSourceChanged
	}
	// The mutable verification phase never waits for capacity. If any batch
	// yields, the next publication attempt takes fresh witnesses for all dates.
	ctx = context.WithValue(ctx, dailyReportNoParkKey{}, true)
	if primaryStart != 0 && lowPriorityDailyReport(ctx) {
		if err := usageReportBeforeBatch(ctx); err != nil {
			return err
		}
		upper, err := readDailyReportLogUpperBound(ctx)
		if err != nil {
			return err
		}
		// Scheduled scopes are closed dates. Check arrivals while a candidate was parked.
		ctx = context.WithValue(ctx, dailyReportLogBoundaryKey{}, upper)
	}
	dependencyChecks := make([]error, len(stages))
	for i, stage := range stages {
		dependencyChecks[i] = checkDailyReportStageDependencies(ctx, stage)
		if err := dependencyChecks[i]; err != nil && !errors.Is(err, errDailyReportSourceChanged) {
			return err
		}
	}
	coverageStarted := time.Now()
	checks, err := readDailyReportStageLogChecks(withDailyReportPhase(ctx, "final_coverage"), stages)
	if err == nil {
		for i, stage := range stages {
			logDailyReportPhase(ctx, stage.Start, "final_coverage_"+stage.Kind, coverageStarted, checks[i].current.Rows)
		}
	}
	if err != nil {
		return err
	}
	for i, stage := range stages {
		err := checkDailyReportStageSource(stage, checks[i])
		if err == nil {
			err = dependencyChecks[i]
		}
		if err == nil {
			err = originalChecks[i]
		}
		if err != nil {
			if !canPreserve(stage, err) {
				return recordDailyReportCoverageIssue(ctx, stage, err)
			}
			coverageLost[DailyReportScope{Start: stage.Start, Kind: stage.Kind}] = true
		}
	}
	monthRevisionUpgrades, err := checkDailyReportPublicationCompleteness(ctx, db, stages, checks, originalMatchedRows)
	if err != nil {
		return err
	}
	if err := usageReportBeforeBatch(ctx); err != nil {
		return err
	}
	var failed dailyReportStage
	var commitAttempted bool
	consumedRevisions := make(map[int64]int64)

	publicationCtx := withDailyReportBatchScope(withDailyReportPhase(ctx, "publication"), primaryStart, "joint")
	publishStarted := time.Now()
	err = executeObservedDailyReportBatch(publicationCtx, 5*time.Second, func(ctx context.Context) error {
		return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var lease SystemTaskLock
			if err := lockForUpdate(tx).Where("type = ? AND task_id = ? AND locked_by = ? AND locked_until >= ?",
				UsageReportTaskType, taskID, runnerID, common.GetTimestamp()).Take(&lease).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrSystemTaskLockLost
				}
				return err
			}
			published := make(map[int64]int, len(revisions))
			required := make(map[int64]int, len(revisions))
			for _, stage := range stages {
				required[stage.Start]++
			}
			for i, stage := range stages {
				removed := tx.Where("generation = ? AND request_generation = ? AND request_revision = ?", stage.Generation, stage.Generation, revisions[stage.Start].RequestedAt).Delete(&stage)
				if removed.Error != nil {
					return removed.Error
				}
				if removed.RowsAffected != 1 {
					return errDailyReportSourceChanged
				}
				err := errDailyReportCoverageDecreased
				if !coverageLost[DailyReportScope{Start: stage.Start, Kind: stage.Kind}] {
					err = publishDailyReportStage(tx, stage, monthRevisionUpgrades[i])
				}
				if canPreserve(stage, err) {
					coverageLost[DailyReportScope{Start: stage.Start, Kind: stage.Kind}] = true
					if err := deferDailyReportDate(tx, stage.Start, stage.Kind, err, &stage.SourceRows); err != nil {
						return err
					}
					continue
				}
				if err != nil {
					failed = stage
					return err
				}
				if err := tx.Where("start = ? AND kind = ?", stage.Start, stage.Kind).Delete(&dailyReportRetry{}).Error; err != nil {
					return err
				}
				revision := revisions[stage.Start]
				if revision.RequestedAt == 0 || (revision.RepairKind != "" && stage.Start != primaryStart) {
					continue
				}
				published[stage.Start]++
				if published[stage.Start] != required[stage.Start] {
					continue
				}
				query := tx.Where("start = ? AND requested_at = ?", stage.Start, revision.RequestedAt)
				if revision.RepairKind != "" {
					query = query.Where("repair_kind = ? AND expected_generation = ?", revision.RepairKind, revision.ExpectedGeneration)
				} else {
					query = query.Where("COALESCE(repair_kind, '') = ''")
				}
				if revision.RepairKind == "" && required[stage.Start] == 1 {
					// An automatic request can complete one side only when both versions are now current.
					query = query.Where("original_replay_version > 0 "+
						"AND EXISTS (SELECT 1 FROM usage_report_days u WHERE u.start = ? AND u.meter_version = ?) "+
						"AND EXISTS (SELECT 1 FROM billing_report_heads h JOIN billing_report_generations g ON g.id = h.generation WHERE h.start = ? AND g.original_replay_version = ? AND g.detail_projection_version = ?)",
						stage.Start, usageReportMeterVersion, stage.Start, CustomerOriginalReplayVersion, CustomerBillingDetailProjectionVersion)
				}
				consumed := query.Delete(&billingReportRebuild{})
				if consumed.Error != nil {
					return consumed.Error
				}
				if consumed.RowsAffected == 1 {
					consumedRevisions[stage.Start] = revision.RequestedAt
				}
				if revision.RepairKind != "" && consumed.RowsAffected != 1 {
					// Roll back the head changes if the approval was superseded.
					return errDailyReportSourceChanged
				}
			}
			commitAttempted = true
			return nil
		})
	})
	if err == nil {
		logDailyReportPhase(ctx, primaryStart, "publication", publishStarted, int64(len(stages)))
	}
	if err != nil && commitAttempted {
		// COMMIT may have reached the database before its acknowledgement was lost.
		// Read back the same immutable heads and conditional acknowledgements.
		probe, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		confirmed := confirmDailyReportPublication(db.WithContext(probe), stages, coverageLost, consumedRevisions)
		if confirmed {
			return nil
		}
	}
	return recordDailyReportCoverageIssue(ctx, failed, err)
}

func recordDailyReportCoverageIssue(ctx context.Context, stage dailyReportStage, err error) error {
	if !errors.Is(err, errDailyReportCoverageDecreased) {
		return err
	}
	retryCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer stop()
	return errors.Join(err, deferDailyReportDate(usageReportMainDB(retryCtx).WithContext(retryCtx), stage.Start, stage.Kind, err, &stage.SourceRows))
}

func publishDailyReportStage(tx *gorm.DB, stage dailyReportStage, allowIncompleteUpgrade bool) error {
	if stage.Kind == DailyReportUsage {
		var current usageReportDay
		err := lockForUpdate(tx).Where("start = ?", stage.Start).Take(&current).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if current.MeterVersion > stage.UsageMeterVersion || current.Generation != stage.Previous {
			return errDailyReportSourceChanged
		}
		if current.Generation != "" {
			if replacesHistoricalReportWithoutSource(stage, current.HistoricalSource, current.SourceRows, current.UpperLogID) {
				return errDailyReportCoverageDecreased
			}
			if stage.HistoricalSource == "" && (current.SourceRows > stage.SourceRows || (stage.Incomplete && !current.Incomplete && !allowIncompleteUpgrade)) {
				return errDailyReportCoverageDecreased
			}
			if err := tx.Model(&usageReportDayRow{}).Where("generation = ? AND user_id = -1", current.Generation).
				Update("retired_at", common.GetTimestamp()).Error; err != nil {
				return err
			}
		}
		head := usageReportDay{HistoricalSource: stage.HistoricalSource, HistoricalMeterVersion: stage.HistoricalMeterVersion, Start: stage.Start, Generation: stage.Generation, AsOf: stage.AsOf, SourceRows: stage.SourceRows, UpperLogID: stage.UpperLogID, Incomplete: stage.Incomplete, RankReady: stage.RankReady, MeterVersion: stage.UsageMeterVersion}
		if stage.HistoricalSource != "" && current.Generation != "" {
			head.SourceRows, head.UpperLogID = current.SourceRows, current.UpperLogID
			head.HistoricalCoverageComplete = current.HistoricalCoverageComplete ||
				(current.HistoricalSource == "" && !current.Incomplete && current.SourceRows > 0 && current.UpperLogID > 0)
		} else if current.HistoricalCoverageComplete && !allowIncompleteUpgrade {
			head.Incomplete = false // The source checks proved that the full prior boundary was restored.
		}
		metadata, err := common.Marshal(head)
		if err != nil {
			return err
		}
		stored := tx.Model(&usageReportDayRow{}).Where("generation = ? AND user_id = -1", stage.Generation).
			Update("payload", string(metadata))
		if stored.Error != nil {
			return stored.Error
		}
		if stored.RowsAffected != 1 {
			return errDailyReportSourceChanged
		}
		return tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "start"}},
			DoUpdates: clause.AssignmentColumns([]string{"generation", "as_of", "source_rows", "upper_log_id", "incomplete", "rank_ready", "meter_version", "historical_source", "historical_meter_version", "historical_coverage_complete"})}).Create(&head).Error
	}
	if stage.IssueRows == nil || stage.IssueRowsGeneration != stage.Generation {
		return errDailyReportSourceChanged
	}
	var current billingReportHead
	err := lockForUpdate(tx).Where("start = ?", stage.Start).Take(&current).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if current.Generation != stage.Previous {
		return errDailyReportSourceChanged
	}
	var old billingReportGeneration
	if current.Generation != "" {
		if err := tx.Where("id = ?", current.Generation).Take(&old).Error; err != nil {
			return err
		}
		if old.OriginalReplayVersion > stage.OriginalReplayVersion || old.DetailProjectionVersion > stage.DetailProjectionVersion {
			return errDailyReportSourceChanged
		}
		if replacesHistoricalReportWithoutSource(stage, old.HistoricalSource, old.Rows, old.UpperLogID) {
			return errDailyReportCoverageDecreased
		}
		if stage.HistoricalSource == "" && (old.Rows > stage.SourceRows || (stage.Incomplete && !old.Incomplete && !allowIncompleteUpgrade)) {
			return errDailyReportCoverageDecreased
		}
		if err := tx.Model(&old).Update("retired_at", common.GetTimestamp()).Error; err != nil {
			return err
		}
	}
	rows, upper, incomplete, historicalCoverageComplete := stage.SourceRows, stage.UpperLogID, stage.Incomplete, false
	if stage.HistoricalSource != "" && old.ID != "" {
		rows, upper = old.Rows, old.UpperLogID
		historicalCoverageComplete = old.HistoricalCoverageComplete ||
			(old.HistoricalSource == "" && !old.Incomplete && old.Rows > 0 && old.UpperLogID > 0)
	} else if old.HistoricalCoverageComplete && !allowIncompleteUpgrade {
		incomplete = false
	}
	stored := tx.Model(&billingReportGeneration{}).Where("id = ?", stage.Generation).
		Updates(map[string]any{"published": true, "as_of": stage.AsOf, "rows": rows, "upper_log_id": upper, "incomplete": incomplete, "historical_source": stage.HistoricalSource,
			"historical_coverage_complete": historicalCoverageComplete, "issue_rows": *stage.IssueRows})
	if stored.Error != nil {
		return stored.Error
	}
	if stored.RowsAffected != 1 {
		return errDailyReportSourceChanged
	}
	head := billingReportHead{Start: stage.Start, Generation: stage.Generation, AsOf: stage.AsOf}
	return tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "start"}},
		DoUpdates: clause.AssignmentColumns([]string{"generation", "as_of"})}).Create(&head).Error
}

func MigrateDailyReports(db *gorm.DB) error {
	return db.AutoMigrate(&usageReportDay{}, &usageReportDayRow{}, &usageReportRank{}, &dailyReportRetry{}, &dailyReportExportReference{}, &dailyReportStage{}, &dailyReportPayloadPart{},
		&billingReportHead{}, &billingReportGeneration{}, &billingReportCustomerDay{}, &billingReportUpstreamDay{}, &billingReportLine{}, &billingReportRebuild{}, &billingReportSourceCursor{}, &UpstreamUsageReceipt{}, &UpstreamUsageBinding{})
}
