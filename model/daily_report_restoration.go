package model

import (
	"context"
	"crypto/sha256"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// The request remains an ordinary source check. Determine eligibility from
// the current heads again on every attempt, including retry and takeover.
func needsDailyReportRestoration(db *gorm.DB, day int64) (bool, error) {
	// Leave mixed-version pairs to the existing upgrade path first.
	var bill billingReportGeneration
	if err := db.Table("billing_report_heads h").Select("g.*").Joins("JOIN billing_report_generations g ON g.id=h.generation AND g.start=h.start").Where("h.start=?", day).Limit(1).Scan(&bill).Error; err != nil {
		return false, err
	}
	if bill.ID != "" && (bill.OriginalReplayVersion != CustomerOriginalReplayVersion || bill.DetailProjectionVersion != CustomerBillingDetailProjectionVersion) {
		return false, nil
	}
	var usage usageReportDay
	if err := db.Where("start=?", day).Limit(1).Find(&usage).Error; err != nil {
		return false, err
	}
	if usage.Generation != "" && usage.MeterVersion != usageReportMeterVersion {
		return false, nil
	}
	return bill.Incomplete || bill.HistoricalSource != "" || usage.Incomplete || usage.HistoricalSource != "", nil
}

type restorationChecksKey struct{}
type restorationCheck struct {
	observed            dailyReportStage
	cutoff              int64
	restore             bool
	partial             bool
	onlinePartial       bool
	missingDeliveryDays map[int64]bool
	refundReferences    bool
	explain             BillingReportExplain
}

func restorationFor(ctx context.Context, scope DailyReportScope) *restorationCheck {
	checks, _ := ctx.Value(restorationChecksKey{}).(map[DailyReportScope]*restorationCheck)
	return checks[scope]
}

func pendingReportLogFailure(month int64) bool {
	failed := false
	statementLogFailures.Range(func(k, _ any) bool {
		key := k.(statementFailureScope)
		failed = key.db == DB && (key.month == 0 || key.month == month)
		return !failed
	})
	return failed
}

// A durable monthly warning and an as-yet unflushed log failure both
// override a matching projection, even with a complete pre-cleanup copy.
func checkRestorationMonth(db *gorm.DB, start int64, keepPartial bool) error {
	if err := checkDailyReportArchive(db, start); err != nil {
		return err
	}
	month := naturalMonthStartAt(start)
	if keepPartial {
		return nil
	}
	if billingRetentionReadable() {
		var n int64
		if err := db.Model(&BillingStatementRetention{}).Where("period_start IN ? AND status=?", []int64{0, month}, BillingStatementRetentionPartial).Count(&n).Error; err != nil {
			return err
		}
		if n > 0 {
			return errDailyReportCoverageDecreased
		}
	}
	if pendingReportLogFailure(month) {
		return errDailyReportCoverageDecreased
	}
	return nil
}

// PrepareDailyReportRestoration compares all affected projections before
// permitting any writes. Only the caller's scheduled run can use the result.
func PrepareDailyReportRestoration(ctx context.Context, start int64, scopes []DailyReportScope, explain BillingReportExplain) (context.Context, error) {
	revisions, _ := ctx.Value(dailyReportRevisionsKey{}).(map[int64]DailyReportRebuildRevision)
	rev := revisions[start]
	if rev.RepairKind != "" {
		return ctx, nil
	}
	manual := rev.RequestedAt != 0 && !rev.SourceCheck && !rev.VersionReplay
	db := usageReportMainDB(ctx)
	// An ordinary day can pull in an incomplete refund day. Scope order
	// groups both projections of each date, so inspect each date only once.
	needed := false
	var last int64
	for _, scope := range scopes {
		if scope.Start == last || (manual && scope.Start == start) {
			continue
		}
		last = scope.Start
		restore, err := needsDailyReportRestoration(db.WithContext(ctx), scope.Start)
		if err != nil {
			return ctx, err
		}
		if restore {
			needed = true
			break
		}
	}
	if !needed {
		return ctx, nil
	}
	if db != usageReportLogDB(ctx) || !DailyReportSourceSupported() || !dailyReportStageOnly(ctx) {
		return ctx, errMissingReportSource
	}
	for _, scope := range scopes {
		if rechecksFor(ctx, scope.Start) == nil && !(manual && scope.Start == start) {
			// Let the independent manual request lead the next run.
			return ctx, ErrDailyReportDeferred
		}
		if scope.Kind == DailyReportBilling {
			if err := admitReportComparison(ctx, scope.Start); err != nil {
				return ctx, err
			}
		}
	}
	checks := make(map[DailyReportScope]*restorationCheck)
	var failed dailyReportStage
	err := withBillingComparisonSnapshot(ctx, func(snapshot context.Context, tx *gorm.DB) error {
		cutoff, err := dailyReportLogCleanupCutoff(snapshot, tx)
		if err != nil {
			return err
		}
		for _, scope := range scopes {
			failed = dailyReportStage{Start: scope.Start, Kind: scope.Kind}
			check := &restorationCheck{cutoff: cutoff, explain: explain}
			if err := checkRestorationMonth(tx, scope.Start, false); err != nil {
				if !errors.Is(err, errDailyReportCoverageDecreased) {
					return err
				}
				check.partial = true
			}
			checks[scope] = check
			if err := check.compare(snapshot, tx, scope, explain); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrBillingStatementSourceIncomplete) || errors.Is(err, errRetainedUsageEvidenceInsufficient) {
			err = errors.Join(errDailyReportCoverageDecreased, err)
		}
		return ctx, recordDailyReportCoverageIssue(ctx, failed, err)
	}
	for _, check := range checks {
		for day := range check.missingDeliveryDays {
			if usage := checks[DailyReportScope{Start: day, Kind: DailyReportUsage}]; usage != nil && usage.onlinePartial {
				usage.partial = true
			}
		}
	}
	for scope, check := range checks {
		if manual && scope.Start == start {
			// An explicit rebuild must still produce its own replacement.
			check.observed.Generation = ""
		} else if check.observed.Generation != "" {
			rechecksFor(ctx, scope.Start).retain(ctx, check.observed)
		}
	}
	return context.WithValue(ctx, restorationChecksKey{}, checks), nil
}

func (r *restorationCheck) compare(ctx context.Context, tx *gorm.DB, scope DailyReportScope, explain BillingReportExplain) error {
	start := scope.Start
	var rows, upper int64
	var previous string
	var complete bool
	var historical string
	var provisional bool
	if scope.Kind == DailyReportBilling {
		var prior billingReportGeneration
		if err := tx.Table("billing_report_heads h").Select("g.*").Joins("JOIN billing_report_generations g ON g.id=h.generation").Where("h.start=?", start).Limit(1).Scan(&prior).Error; err != nil {
			return err
		}
		if prior.ID != "" && (!prior.Published || prior.OriginalReplayVersion != CustomerOriginalReplayVersion || prior.DetailProjectionVersion != CustomerBillingDetailProjectionVersion) {
			return ErrDailyReportDeferred
		}
		previous, rows, upper = prior.ID, prior.Rows, prior.UpperLogID
		provisional = prior.AsOf < start+billingReportDaySeconds+dailyReportCloseDelay
		r.restore = prior.Incomplete || prior.HistoricalSource != ""
		historical = prior.HistoricalSource
		complete = prior.HistoricalCoverageComplete && historical == dailyReportSourceDetails
	} else {
		var prior usageReportDay
		if err := tx.Where("start=?", start).Limit(1).Find(&prior).Error; err != nil {
			return err
		}
		if prior.Generation != "" && prior.MeterVersion != usageReportMeterVersion {
			return ErrDailyReportDeferred
		}
		previous, rows, upper = prior.Generation, prior.SourceRows, prior.UpperLogID
		r.restore = prior.Incomplete || prior.HistoricalSource != ""
		historical = prior.HistoricalSource
		complete = prior.HistoricalCoverageComplete && historical == dailyReportSourceSummary
	}
	// A frozen summary of unknown provenance cannot be displaced by
	// residual logs just because the cleanup job is no longer present.
	// An unavailable zero-row placeholder has no preserved projection.
	// Apply the missing-day rules: no cleanup and actual, verified inputs.
	missing := historical == dailyReportSourceMissing && rows == 0 && r.cutoff == 0
	if missing {
		// Task retention keeps the newest cleanup, not necessarily the
		// widest one. With no frozen boundary even an unknown cutoff matters.
		var priorCleanup int64
		if err := tx.Model(&SystemTask{}).Where("type = ?", SystemTaskTypeLogCleanup).Limit(1).Select("id").Scan(&priorCleanup).Error; err != nil {
			return err
		}
		missing = priorCleanup == 0
	}
	if historical != "" && !missing && (!complete || rows <= 0 || upper <= 0) {
		return errMissingReportSource
	}
	// An already partial online generation can still account for verified
	// additions. A partial result may never displace a frozen or stronger one.
	r.onlinePartial = r.restore && historical == "" && rows > 0 && upper > 0
	if r.partial && !r.onlinePartial {
		return errDailyReportCoverageDecreased
	}
	if r.cutoff > start && r.onlinePartial {
		r.partial = true
	} else if r.cutoff > start && (previous == "" || rows <= 0 || upper <= 0 || r.restore && !complete) {
		return errDailyReportCoverageDecreased
	}
	if rows > 0 {
		if upper <= 0 {
			return errDailyReportCoverageDecreased
		}
		old, err := readDailyReportDateCoverage(ctx, start, scope.Kind, upper)
		if err != nil {
			return err
		}
		if old.Rows < rows {
			return errMissingReportSource
		}
	}
	if scope.Kind == DailyReportBilling {
		c := &billingDayComparison{digest: sha256.New(), recheck: &r.observed, restoring: true}
		c.Start, c.ByUser = start, make(map[int]*BillingDayDifference)
		snapshot := ctx.Value(billingComparisonSnapshotKey{}).(*billingComparisonSnapshot)
		snapshot.usedRefundReferences = false
		if err := projectBillingReportDay(ctx, start, "", "", nil, explain, c); err != nil {
			return err
		}
		if err := c.validateRecheck(ctx, tx, previous); err != nil {
			return err
		}
		if len(c.missingDeliveryDays) > 0 {
			if !r.onlinePartial {
				return errDailyReportCoverageDecreased
			}
			r.partial = true
			r.missingDeliveryDays = c.missingDeliveryDays
		}
		r.refundReferences = snapshot.usedRefundReferences
		if provisional || missing {
			r.observed.Generation = ""
		}
		r.observed.reviewed = ctx.Value(comparedGuardsKey{}).(map[int64][]billingReviewGuard)[start]
	} else {
		date := time.Unix(start, 0).In(UsageAnalyticsZone()).Format(time.DateOnly)
		if err := buildUsageReportDay(ctx, date, "", "", nil, nil, &r.observed); err != nil {
			return err
		}
		if r.observed.Generation != "" {
			// A missing publication marker cannot serve pinned references.
			var n int64
			if err := tx.Model(&usageReportDayRow{}).Where("generation=? AND user_id=-1 AND COALESCE(unavailable_at,0)=0 AND payload<>?", previous, "").Count(&n).Error; err != nil {
				return err
			}
			if n == 0 || missing {
				r.observed.Generation = ""
			}
		}
	}
	if (r.restore || previous == "") && r.observed.SourceRows == 0 {
		return errMissingReportSource
	}
	r.observed.Previous = previous
	return nil
}

// Lock in the same order as a replacement. Preserve the generation and its
// AsOf, including for callers that already hold a generation reference.
func confirmRestoredHead(tx *gorm.DB, s dailyReportStage) error {
	var updated *gorm.DB
	if s.Kind == DailyReportBilling {
		if err := lockReportHeads(tx, []int64{s.Start}); err != nil {
			return err
		}
		var guards []billingReviewGuard
		if err := lockForUpdate(tx).Where("start=?", s.Start).Order("user_id").Find(&guards).Error; err != nil {
			return err
		}
		if !slices.Equal(guards, s.reviewed) {
			return errDailyReportSourceChanged
		}
		if s.restoration.partial {
			var g billingReportGeneration
			return lockForUpdate(tx).Select("id").Where("id=? AND start=? AND published=? AND incomplete=? AND COALESCE(historical_source,'')=''", s.Generation, s.Start, true, true).Take(&g).Error
		}
		if !s.restoration.restore {
			return nil
		}
		updated = tx.Model(&billingReportGeneration{}).Where("id=? AND start=? AND published=? AND (incomplete=? OR historical_source<>'')", s.Generation, s.Start, true, true).Updates(map[string]any{"incomplete": false, "historical_source": "", "historical_coverage_complete": false, "upper_log_id": s.UpperLogID})
	} else {
		var head usageReportDay
		if err := lockForUpdate(tx).Where("start=? AND generation=?", s.Start, s.Generation).Take(&head).Error; err != nil {
			return err
		}
		var marker usageReportDayRow
		if err := lockForUpdate(tx).Where("generation=? AND user_id=-1 AND COALESCE(unavailable_at,0)=0 AND payload<>?", s.Generation, "").Take(&marker).Error; err != nil {
			return err
		}
		if s.restoration.partial {
			if !head.Incomplete || head.HistoricalSource != "" {
				return errDailyReportSourceChanged
			}
			return nil
		}
		if !s.restoration.restore {
			return nil
		}
		head.Incomplete, head.HistoricalSource, head.HistoricalCoverageComplete, head.HistoricalMeterVersion, head.UpperLogID = false, "", false, 0, s.UpperLogID
		raw, err := common.Marshal(head)
		if err != nil {
			return err
		}
		if string(marker.Payload) != string(raw) {
			stored := tx.Model(&marker).Update("payload", string(raw))
			if stored.Error != nil {
				return stored.Error
			}
			if stored.RowsAffected != 1 {
				return errDailyReportSourceChanged
			}
		}
		updated = tx.Model(&head).Where("generation=? AND (incomplete=? OR historical_source<>'')", s.Generation, true).Updates(map[string]any{"incomplete": false, "historical_source": "", "historical_meter_version": 0, "historical_coverage_complete": false, "upper_log_id": s.UpperLogID})
	}
	if updated.Error != nil {
		return updated.Error
	}
	if updated.RowsAffected != 1 {
		return errDailyReportSourceChanged
	}
	return nil
}

// A restored report may have intact user leaves but lack a model total
// or a ranking row. Compare the same projections used by the writer.
func sameUsageProjections(ctx context.Context, db *gorm.DB, generation string, totals map[usageReportModelKey]*usageMetricsAcc, upstream []usageReportUpstreamLeaf) (bool, error) {
	var row usageReportDayRow
	if err := db.Where("generation=? AND user_id=?", generation, usageReportModelScope).Limit(1).Find(&row).Error; err != nil || row.Generation == "" {
		return false, err
	}
	raw, err := dailyReportPayload(ctx, db, generation, reportUsagePayload, usageReportModelScope, row.Payload)
	if err != nil {
		return false, err
	}
	expected, err := usageReportModelPayload(totals)
	if err != nil || raw != string(expected) {
		return false, err
	}
	ranks := make(map[[3]string]usageReportRank)
	for _, r := range usageReportRanks(generation, totals, upstream) {
		payload, err := common.Marshal(r.NonToken)
		if err != nil {
			return false, err
		}
		r.NonTokenPayload, r.NonToken, r.TokenUsage = string(payload), nil, nil
		ranks[[3]string{r.Kind, r.Subject, r.URLHash}] = r
	}
	for after := int64(0); ; {
		if err := usageReportBeforeBatch(ctx); err != nil {
			return false, err
		}
		var batch []usageReportRank
		if err := db.Where("generation=? AND id>?", generation, after).Order("id").Limit(100).Find(&batch).Error; err != nil {
			return false, err
		}
		for _, r := range batch {
			after, r.ID = r.ID, 0
			key := [3]string{r.Kind, r.Subject, r.URLHash}
			if same, err := sameReportFacts(ranks[key], r); err != nil || !same {
				return false, err
			}
			delete(ranks, key)
		}
		if len(batch) < 100 {
			return len(ranks) == 0, nil
		}
	}
}

// PostgreSQL supplies row and dependency revisions. Delivery keys may span
// dates, so validate them again even when the in-day tuple revision matches.
// On other engines replay the projections against the actual release target.
func revalidateRestoration(ctx context.Context, stages []dailyReportStage) (dailyReportStage, error) {
	var failed dailyReportStage
	if len(stages) == 0 || stages[0].restoration == nil {
		return failed, nil
	}
	err := withBillingComparisonSnapshot(ctx, func(snapshot context.Context, tx *gorm.DB) error {
		for _, stage := range stages {
			failed = stage
			if stage.Kind == DailyReportBilling {
				c := &billingDayComparison{digest: sha256.New(), restoring: true}
				c.Start, c.ByUser = stage.Start, make(map[int]*BillingDayDifference)
				// A manual refund depends on its original debit and unique
				// reference across all dates, outside the PostgreSQL day digest.
				if tx.Dialector.Name() != "postgres" || stage.restoration.refundReferences {
					c.target, c.recheck = &stage, &dailyReportStage{}
					if err := projectBillingReportDay(snapshot, stage.Start, "", "", nil, stage.restoration.explain, c); err != nil {
						return err
					}
					if c.recheck.Generation != stage.Generation || c.recheck.Previous != stage.Previous {
						return errDailyReportSourceChanged
					}
				}
				if err := c.validateRecheck(snapshot, tx, c.Previous); err != nil {
					return err
				}
				if !maps.Equal(c.missingDeliveryDays, stage.restoration.missingDeliveryDays) {
					return errDailyReportCoverageDecreased
				}
			} else if tx.Dialector.Name() != "postgres" {
				target := stage
				date := time.Unix(stage.Start, 0).In(UsageAnalyticsZone()).Format(time.DateOnly)
				if err := buildUsageReportDay(snapshot, date, "", "", nil, nil, &target); err != nil {
					return err
				}
				if target.Generation != stage.Generation || target.Previous != stage.Previous {
					return errDailyReportSourceChanged
				}
			}
		}
		return nil
	})
	return failed, err
}
