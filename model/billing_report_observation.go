package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const BillingComparisonTaskType = "billing_day_comparison"

// This table is deliberately separate from the public head, stages,
// maintenance attestations and version dependencies. No observation grants
// permission to confirm, export, delete or overwrite a published day.
type billingReportObservation struct {
	Maintenance    int64  `gorm:"primaryKey;autoIncrement:false"`
	Start          int64  `gorm:"primaryKey;autoIncrement:false"`
	Attempt        int    `gorm:"primaryKey;autoIncrement:false"`
	Phase          string `gorm:"size:16;not null"`
	SnapshotAt     int64
	Previous       string `gorm:"size:32"`
	UpperLogID     int64
	Digest         string `gorm:"size:64"`
	Rows           int64
	Unresolved     bool
	StabilityRetry bool
	ProtectedUsers int
	ReplayVersion  int
	DetailVersion  int
	EvidenceHash   string `gorm:"size:64"`
	Evidence       BillingStatementJSON
}

func comparisonMaintenance(db *gorm.DB) (int64, error) {
	var m BillingStatementMaintenance
	if err := db.Session(&gorm.Session{}).First(&m, billingStatementMaintenanceRowID).Error; err != nil {
		return 0, err
	}
	if !m.Enabled || m.Reason != statementPauseReason {
		return 0, nil
	}
	var audit BillingStatementAudit
	if err := db.Select("id", "created_at").Where("idempotency_key = ? AND action = ? AND actor_id = ? AND reason = ?", fmt.Sprintf("statement-pause:%d", m.Generation), "maintenance_begin", 0, statementPauseReason).Take(&audit).Error; err != nil {
		return 0, err
	}
	if audit.CreatedAt <= 0 {
		return 0, ErrBillingStatementMaintenanceActive
	}
	return m.Generation, nil
}

// Every pass selects at most one day. A late first pass never substitutes for
// a second snapshot. Retry unresolved evidence at most once per Shanghai day.
func nextBillingObservation(now time.Time, history []billingReportObservation) (billingReportObservation, bool) {
	local := now.In(UsageAnalyticsZone())
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, local.Location()).Unix()
	if local.Unix() < today+dailyReportCloseDelay {
		today -= billingReportDaySeconds
	}
	latest := make(map[int64]billingReportObservation)
	for _, r := range history {
		if r.Attempt > latest[r.Start].Attempt {
			latest[r.Start] = r
		}
	}
	var retry, backfill billingReportObservation
	for start := today - billingReportDaySeconds; start >= today-dailyReportLookbackSeconds; start -= billingReportDaySeconds {
		old := latest[start]
		next := billingReportObservation{Start: start, Attempt: old.Attempt + 1}
		switch {
		case old.Attempt == 0:
			next.Phase = "initial"
			if start == today-billingReportDaySeconds {
				return next, true
			}
			if backfill.Start == 0 {
				backfill = next
			}
		case start > today-2*billingReportDaySeconds:
			continue
		case old.Phase == "initial":
			next.Phase = "review"
			return next, true
		case old.Unresolved && old.SnapshotAt < time.Unix(today+dailyReportCloseDelay, 0).UnixNano():
			next.Phase = "retry"
			retry = next
		}
	}
	if retry.Start != 0 {
		return retry, true
	}
	return backfill, backfill.Start != 0
}

// A successful scheduler pass need not have produced evidence. Only report
// a saved observation after the lease-checked transaction has committed.
type BillingComparisonOutcome string

type BillingComparisonTaskResult struct {
	BillingComparisonMetrics
	Outcome   BillingComparisonOutcome `json:"outcome"`
	Saved     int                      `json:"observations_saved"`
	ElapsedMS int64                    `json:"elapsed_ms"`
}

const (
	ComparisonDeferred BillingComparisonOutcome = "deferred"
	ComparisonFailed   BillingComparisonOutcome = "failed"
	ComparisonInactive BillingComparisonOutcome = "inactive"
	ComparisonIdle     BillingComparisonOutcome = "no_work"
	ComparisonEmpty    BillingComparisonOutcome = "empty_day_saved"
	ComparisonSaved    BillingComparisonOutcome = "day_saved"
	ComparisonDraft    BillingComparisonOutcome = "draft_saved"
)

func RunBillingComparison(ctx context.Context, taskID, runnerID string, explain BillingDraftExplainer) (BillingComparisonOutcome, error) {
	db := usageReportMainDB(ctx)
	if db == nil || db != usageReportLogDB(ctx) || statementCallbacksRegistered(DB) || statementCallbacksRegistered(db) {
		return "", ErrBillingStatementMaintenanceActive
	}
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	generation, err := billingObservationEpoch(db.WithContext(probe))
	if err != nil {
		return "", err
	}
	if generation == 0 {
		return ComparisonInactive, nil
	}
	now := time.Now()
	var next billingReportObservation
	var due bool
	if BillingStatementsPaused() {
		var history []billingReportObservation
		if err := db.WithContext(probe).Select("start", "attempt", "phase", "unresolved", "snapshot_at", "previous", "replay_version", "detail_version").
			Where("maintenance = ? AND start >= ?", generation, now.Unix()-dailyReportLookbackSeconds-2*billingReportDaySeconds).Find(&history).Error; err != nil {
			return "", err
		}
		var heads []billingReportHead
		if err := db.WithContext(probe).Select("start", "generation").Where("start >= ?", now.Unix()-dailyReportLookbackSeconds-2*billingReportDaySeconds).Find(&heads).Error; err != nil {
			return "", err
		}
		published := make(map[int64]string, len(heads))
		for _, head := range heads {
			published[head.Start] = head.Generation
		}
		for i := range history {
			r := &history[i]
			if head := published[r.Start]; head != "" && (head != r.Previous || r.ReplayVersion != CustomerOriginalReplayVersion || r.DetailVersion != CustomerBillingDetailProjectionVersion) {
				r.Unresolved = true
				r.SnapshotAt = 0
			}
		}
		next, due = nextBillingObservation(now, history)
	} else {
		next, due, err = selectPublishedReview(db.WithContext(probe), generation, now)
		if err != nil {
			return "", err
		}
	}
	cancel()
	if !due && !BillingStatementsPaused() {
		return ComparisonInactive, nil
	}
	if !due {
		return compareNextPausedDraft(ctx, db, taskID, runnerID, generation, now, explain)
	}
	var daily BillingReportExplain
	if explain != nil {
		daily = func(log *Log, row *CustomerExportRow) { explain(log, row, common.QuotaPerUnit) }
	}
	if metrics, _ := ctx.Value(comparisonMetricsKey{}).(*BillingComparisonMetrics); metrics != nil {
		metrics.Day = next.Start
		metrics.Phase = next.Phase
	}
	report, err := CompareBillingReportDay(ctx, next.Start, daily)
	if err != nil {
		return "", err
	}
	var priorHead, priorDigest string
	if next.Attempt > 1 {
		var prior billingReportObservation
		readCtx, stop := context.WithTimeout(ctx, dailyReportBatchTimeout(ctx))
		err := db.WithContext(readCtx).Where("maintenance = ? AND start = ? AND attempt = ?", generation, next.Start, next.Attempt-1).Take(&prior).Error
		stop()
		if err != nil {
			return "", err
		}
		priorHead, priorDigest = prior.Previous, prior.Digest
		var previous BillingDayComparison
		if prior.EvidenceHash != fmt.Sprintf("%x", sha256.Sum256([]byte(prior.Evidence))) {
			return "", ErrBillingStatementSourceIncomplete
		}
		if err := common.UnmarshalJsonStr(string(prior.Evidence), &previous); err != nil {
			return "", err
		}
		if previous.Start != next.Start || previous.Digest != prior.Digest || previous.SnapshotAt != prior.SnapshotAt || previous.SnapshotAt >= report.SnapshotAt || previous.ByUser == nil {
			return "", ErrBillingStatementSourceIncomplete
		}
		for id, old := range previous.ByUser {
			current := report.ByUser[id]
			if old == nil || current == nil || old.Digest != current.Digest || old.ArkPending != current.ArkPending || old.DeliveryGaps != current.DeliveryGaps {
				report.ChangedUsers = append(report.ChangedUsers, id)
			}
		}
		for id := range report.ByUser {
			if _, found := previous.ByUser[id]; !found {
				report.ChangedUsers = append(report.ChangedUsers, id)
			}
		}
		slices.Sort(report.ChangedUsers)
	}
	next.Maintenance = generation
	next.ReplayVersion, next.DetailVersion = CustomerOriginalReplayVersion, CustomerBillingDetailProjectionVersion
	next.SnapshotAt, next.Previous, next.UpperLogID = report.SnapshotAt, report.Previous, report.UpperLogID
	next.Digest, next.Rows = report.Digest, report.Rows
	next.Unresolved = report.ConflictingOwners || report.Incomplete || report.Rows == 0
	for _, user := range report.ByUser {
		if user.ArkPending || user.DeliveryGaps > 0 || user.UnreadableReference > 0 || user.MissingSource > 0 || user.Changed > 0 || (report.Previous != "" && user.MissingProjection > 0) {
			next.Unresolved = true
		}
	}
	if len(report.ChangedUsers) > 0 {
		next.StabilityRetry = !next.Unresolved && (next.Phase == "review" || priorHead != report.Previous)
		next.Unresolved = true
	}
	raw, err := common.Marshal(report)
	if err != nil {
		return "", err
	}
	if len(raw) > 2*1024*1024 {
		return "", errors.New("daily comparison exceeds the report payload budget")
	}
	next.Evidence = BillingStatementJSON(raw)
	next.EvidenceHash = fmt.Sprintf("%x", sha256.Sum256(raw))
	var guards *billingGuardPlan
	if next.Attempt >= 2 && next.Previous != "" {
		ctx = withReviewResume(ctx, db, next, &guards)
		if err := BillingReviewResume(ctx)(ctx); err != nil {
			return "", err
		}
	}
	guards, err = prepareBillingReviewGuards(ctx, db, next, report)
	if err != nil {
		return "", err
	}
	err = saveBillingComparison(ctx, db, taskID, runnerID, generation, func(tx *gorm.DB) error {
		var head billingReportHead
		if err := lockForUpdate(tx).Where("start = ?", next.Start).Limit(1).Find(&head).Error; err != nil {
			return err
		}
		if err := checkReviewHead(tx, next, head); err != nil {
			return err
		}
		if err := preserveBillingReviewGuards(tx, guards); err != nil {
			return err
		}
		if guards != nil {
			next.ProtectedUsers = len(guards.existing) + len(guards.additions)
			if !BillingStatementsPaused() && (next.Phase == "review" || priorHead != next.Previous || priorDigest != next.Digest) && reviewNeedsProjection(report, guards.existing) {
				if err := mergeReportSource(tx, billingReportRebuild{Start: next.Start, SourceCheck: true, SourcePage: report.Digest}); err != nil {
					return err
				}
			}
		}
		return tx.Create(&next).Error
	})
	if err != nil {
		// A failed commit acknowledgement must not replay a committed attempt.
		probe, stop := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer stop()
		var saved int64
		if db.WithContext(probe).Model(&billingReportObservation{}).Where("maintenance=? AND start=? AND attempt=? AND evidence_hash=?", generation, next.Start, next.Attempt, next.EvidenceHash).Count(&saved).Error != nil || saved != 1 {
			return "", err
		}
	}
	if report.Rows == 0 && len(report.ByUser) == 0 {
		return ComparisonEmpty, nil
	}
	return ComparisonSaved, nil
}

func saveBillingComparison(ctx context.Context, db *gorm.DB, taskID, runnerID string, generation int64, save func(*gorm.DB) error) error {
	if err := beforeDailyReportWrite(ctx, 1); err != nil {
		return err
	}
	return executeDailyReportBatch(ctx, func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, dailyReportBatchTimeout(ctx))
		defer cancel()
		// On MySQL the epoch lookup can open a repeatable-read view before
		// the day lock. Pending work committed while waiting must be visible.
		var opts []*sql.TxOptions
		if db.Dialector.Name() == "mysql" {
			opts = append(opts, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
		}
		return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var lease SystemTaskLock
			if err := lockForUpdate(tx).Where("type = ? AND task_id = ? AND locked_by = ? AND locked_until >= ?", BillingComparisonTaskType, taskID, runnerID, common.GetTimestamp()).Take(&lease).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrSystemTaskLockLost
				}
				return err
			}
			current, err := billingObservationEpoch(lockForUpdate(tx))
			if err != nil {
				return err
			}
			if current != generation {
				return ErrBillingStatementMaintenanceActive
			}
			return save(tx)
		}, opts...)
	})
}
