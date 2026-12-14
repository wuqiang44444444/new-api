package model

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Exercise the same claim, boundary, checkpoint takeover and conditional
// publication as the scheduled worker. No pruning is allowed in these tests.
func runScheduledReportFixture(t *testing.T, start int64, scopes []DailyReportScope, beforePublish func(context.Context)) {
	t.Helper()
	base := WithLowPriorityDailyReport(t.Context())
	revisions, err := DailyReportRebuildRevisions(base, scopes)
	require.NoError(t, err)
	ctx, err := WithDailyReportLogBoundary(WithDailyReportRebuildRevisions(WithScheduledReportRechecks(StageDailyReport(base)), revisions))
	require.NoError(t, err)
	ctx, err = WithInitialReportBoundary(ctx, scopes, start)
	require.NoError(t, err)
	ctx, err = PrepareDailyReportRestoration(ctx, start, scopes, nil)
	require.NoError(t, err)
	ready, err := DailyReportStagesReady(ctx, scopes, revisions[start].RequestedAt)
	require.NoError(t, err)
	for i, s := range scopes {
		if ready[i] {
			continue
		}
		require.NoError(t, CheckMissingDailyReportSource(ctx, s))
		if s.Kind == DailyReportBilling {
			require.NoError(t, BuildBillingReportDay(ctx, s.Start, "billing-test", "runner", nil, nil))
		} else {
			require.NoError(t, BuildUsageReportDay(ctx, time.Unix(s.Start, 0).In(UsageAnalyticsZone()).Format(time.DateOnly), "billing-test", "runner", nil))
		}
	}
	if beforePublish != nil {
		beforePublish(ctx)
	}
	require.NoError(t, PublishScheduledDailyReport(ctx, scopes, "billing-test", "runner", start, revisions))
}

func TestScheduledReportConvergence(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	ctx := t.Context()
	today := start + 86400
	require.NoError(t, db.Create(&Channel{Id: 21, Name: "test"}).Error)
	charge := func(at int64) {
		t.Helper()
		require.NoError(t, db.Create(&Log{UserId: 7, TokenId: 1, ChannelId: 21, Type: LogTypeConsume, Quota: 50, ModelName: "example", CreatedAt: at}).Error)
	}
	charge(start + 1)
	_, err := DiscoverCustomerOriginalReplayDays(ctx, today, today+14400)
	require.NoError(t, err)
	day, rev, due, only, err := NextDailyReportDay(ctx, today, today+14400)
	require.NoError(t, err)
	require.True(t, due)
	require.False(t, only)
	require.Equal(t, start, day)
	require.Zero(t, rev)
	scopes, err := DailyReportScopes(ctx, day, today, today+14400, only)
	require.NoError(t, err)
	require.Len(t, scopes, 2)
	// The initial candidate survives a takeover after an unrelated day advanced the ID.
	staged, err := WithDailyReportLogBoundary(StageDailyReport(WithLowPriorityDailyReport(ctx)))
	require.NoError(t, err)
	require.NoError(t, BuildBillingReportDay(staged, start, "billing-test", "runner", nil, nil))
	charge(today + 1)
	runScheduledReportFixture(t, start, scopes, func(context.Context) { charge(start + 2) })
	var pending billingReportRebuild
	require.NoError(t, db.First(&pending).Error)
	require.Equal(t, reportReviewAt(start), pending.CheckAfter)
	require.True(t, pending.SourceCheck)
	require.NoError(t, DiscoverLateBillingReportDays(ctx, today))
	charge(start + 3)
	require.NoError(t, DiscoverLateBillingReportDays(ctx, today))
	day, _, _, _, err = NextDailyReportDay(ctx, today, today+14401)
	require.NoError(t, err)
	assert.NotEqual(t, start, day)
	var request billingReportRebuild
	require.NoError(t, db.First(&request).Error)
	assert.Equal(t, pending.RequestedAt, request.RequestedAt)
	assert.Zero(t, request.FollowupAt)
	runScheduledReportFixture(t, start, scopes, func(context.Context) {
		// An overlapping discovery of the exact same page must not create work.
		require.NoError(t, db.Model(&billingReportSourceCursor{}).Where("id=1").Update("last_overlap_at", 0).Error)
		require.NoError(t, DiscoverLateBillingReportDays(ctx, today))
	})
	var n int64
	require.NoError(t, db.Model(&billingReportRebuild{}).Count(&n).Error)
	require.Zero(t, n)
	runScheduledReportFixture(t, start, scopes, nil)
	require.NoError(t, db.Model(&billingReportGeneration{}).Count(&n).Error)
	assert.EqualValues(t, 2, n)
	require.NoError(t, db.Model(&billingReportLine{}).Count(&n).Error)
	assert.EqualValues(t, 4, n)
	require.NoError(t, db.Model(&dailyReportStage{}).Count(&n).Error)
	assert.Zero(t, n)
}

func TestScheduledClaimRetainsUncoveredRevision(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	require.NoError(t, db.Create(&Log{UserId: 7, ChannelId: 21, Type: LogTypeConsume, CreatedAt: start + 1, Quota: 40}).Error)
	scopes := []DailyReportScope{{Start: start, Kind: DailyReportBilling}, {Start: start, Kind: DailyReportUsage}}
	require.NoError(t, mergeReportSource(db, billingReportRebuild{Start: start, SourceCheck: true, RequestedAt: 1, SourcePage: "A"}))
	runScheduledReportFixture(t, start, scopes, func(context.Context) {
		for _, page := range []string{"A", "B", "B", "C"} {
			require.NoError(t, mergeReportSource(db, billingReportRebuild{Start: start, SourceCheck: true, RequestedAt: 2, SourcePage: page}))
		}
	})
	var next billingReportRebuild
	require.NoError(t, db.First(&next).Error)
	assert.EqualValues(t, 2, next.RequestedAt)
	assert.False(t, next.Claimed)
	assert.Zero(t, next.FollowupAt)
	runScheduledReportFixture(t, start, scopes, nil)
	var n int64
	require.NoError(t, db.Model(&billingReportRebuild{}).Count(&n).Error)
	assert.Zero(t, n)
	require.NoError(t, db.Model(&billingReportGeneration{}).Count(&n).Error)
	assert.EqualValues(t, 1, n)
}

func setupActiveReportReview(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.AutoMigrate(&BillingStatementMaintenance{}, &BillingStatementAudit{}))
	require.NoError(t, db.Save(&BillingStatementMaintenance{ID: billingStatementMaintenanceRowID, Generation: 1}).Error)
	require.NoError(t, db.Create(&SystemTaskLock{Type: BillingComparisonTaskType, TaskID: "compare", LockedBy: "runner", LockedUntil: time.Now().Add(time.Hour).Unix()}).Error)
}

func TestScheduledHistoricalGapAfterCursorExhaustion(t *testing.T) {
	db, base, _ := setupBillingReportTest(t)
	setupActiveReportReview(t, db)
	ctx := t.Context()
	start := base - 121*86400
	require.NoError(t, db.Create(&Channel{Id: 21, Name: "test"}).Error)
	require.NoError(t, db.Create(&Log{UserId: 7, TokenId: 1, ChannelId: 21, ModelName: "example", Type: LogTypeConsume, CreatedAt: start + 1, Quota: 100}).Error)
	require.NoError(t, db.Create(&billingReportSourceCursor{ID: billingReportReplayCursorID, OriginalReplayVersion: CustomerOriginalReplayVersion, DetailProjectionVersion: CustomerBillingDetailProjectionVersion}).Error)
	for i := range 2 {
		today := base + int64(i)*86400
		for range 2 {
			_, err := DiscoverCustomerOriginalReplayDays(ctx, today, today)
			require.NoError(t, err)
		}
		day, _, due, only, err := NextDailyReportDay(ctx, today, today)
		require.NoError(t, err)
		require.True(t, due)
		require.Equal(t, start, day)
		scopes, err := DailyReportScopes(ctx, day, today, today, only)
		require.NoError(t, err)
		if i == 1 {
			require.Equal(t, []DailyReportScope{{Start: start, Kind: DailyReportUsage}}, scopes)
		}
		runScheduledReportFixture(t, start, scopes, nil)
		if i == 0 {
			require.NoError(t, db.Where("start=?", start).Delete(&usageReportDay{}).Error)
		}
	}
	for _, want := range []BillingComparisonOutcome{ComparisonSaved, ComparisonSaved, ComparisonInactive} {
		got, err := RunBillingComparison(ctx, "compare", "runner", nil)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	var n int64
	for _, table := range []any{&billingReportGeneration{}, &billingReportLine{}, &billingReviewGuard{}} {
		require.NoError(t, db.Model(table).Count(&n).Error)
		assert.EqualValues(t, 1, n)
	}
	require.NoError(t, db.Model(&billingReportObservation{}).Count(&n).Error)
	assert.EqualValues(t, 2, n)
}

func TestScheduledReviewBarrierAndSameDayStability(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	setupActiveReportReview(t, db)
	ctx := t.Context()
	require.NoError(t, db.Create(&Channel{Id: 21, Name: "test"}).Error)
	require.NoError(t, db.Create(&Log{UserId: 7, TokenId: 1, ChannelId: 21, ModelName: "example", Type: LogTypeConsume, CreatedAt: start + 1, Quota: 100}).Error)
	scopes := []DailyReportScope{{Start: start, Kind: DailyReportBilling}, {Start: start, Kind: DailyReportUsage}}
	runScheduledReportFixture(t, start, scopes, nil)
	run := func(want BillingComparisonOutcome) {
		t.Helper()
		got, err := RunBillingComparison(ctx, "compare", "runner", nil)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	run(ComparisonSaved)
	var head billingReportHead
	require.NoError(t, db.First(&head).Error)
	resume := withReviewResume(ctx, db, billingReportObservation{Start: start, Attempt: 2, Previous: head.Generation}, new(*billingGuardPlan))
	require.NoError(t, BillingReviewResume(resume)(ctx))
	require.NoError(t, db.Create(&Log{UserId: 7, TokenId: 1, ChannelId: 21, ModelName: "example", Type: LogTypeConsume, CreatedAt: start + 2, Quota: 1}).Error)
	require.NoError(t, db.Create(&billingReportRebuild{Start: start, SourceCheck: true, RequestedAt: 1}).Error)
	require.ErrorIs(t, BillingReviewResume(resume)(ctx), errDailyReportSourceChanged)
	run(ComparisonInactive)
	runScheduledReportFixture(t, start, scopes, nil)
	require.ErrorIs(t, BillingReviewResume(resume)(ctx), errDailyReportSourceChanged)
	run(ComparisonSaved)
	var review billingReportObservation
	require.NoError(t, db.Where("attempt=2").First(&review).Error)
	require.True(t, review.Unresolved)
	require.True(t, review.StabilityRetry)
	require.NotEqual(t, head.Generation, review.Previous)
	run(ComparisonSaved)
	run(ComparisonInactive)
	var count int64
	require.NoError(t, db.Model(&billingReviewGuard{}).Where("reviewed_generation=?", review.Previous).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	require.NoError(t, db.Model(&billingReportLine{}).Count(&count).Error)
	assert.EqualValues(t, 3, count)
}

func TestScheduledReviewYieldsToOlderMissingEvidence(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	now := time.Unix(start+86400+14400, 0)
	older := start - 121*86400
	for _, day := range []int64{older, start} {
		require.NoError(t, db.Create(&Log{UserId: 7, Type: LogTypeConsume, CreatedAt: day + 1, Quota: 100}).Error)
		require.NoError(t, BuildBillingReportDay(t.Context(), day, "billing-test", "runner", nil, nil))
	}
	choose := func(want int64) {
		t.Helper()
		next, ok, err := selectPublishedReview(db, 1, now)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, want, next.Start)
	}
	choose(start)
	for i, day := range []int64{start, older, start} {
		raw, err := common.Marshal(BillingComparisonTaskResult{BillingComparisonMetrics: BillingComparisonMetrics{Day: day, Phase: "initial"}, Outcome: ComparisonDeferred})
		require.NoError(t, err)
		require.NoError(t, db.Create(&SystemTask{TaskID: fmt.Sprint(i), Type: BillingComparisonTaskType, Status: SystemTaskStatusSucceeded, Result: string(raw)}).Error)
	}
	choose(older)
}

func TestScheduledMissingSourceRemainsPending(t *testing.T) {
	db, base, _ := setupBillingReportTest(t)
	start := base - 100*86400
	ctx := StageDailyReport(t.Context())
	scope := DailyReportScope{Start: start, Kind: DailyReportBilling}
	err := CheckMissingDailyReportSource(ctx, scope)
	require.ErrorIs(t, err, errMissingReportSource)
	require.NoError(t, DeferDailyReportDate(ctx, start, scope.Kind, err))
	var pending dailyReportRetry
	require.NoError(t, db.First(&pending).Error)
	assert.True(t, pending.CoverageIssue)
	var n int64
	require.NoError(t, db.Model(&billingReportGeneration{}).Count(&n).Error)
	require.Zero(t, n)
	require.NoError(t, DiscoverLateBillingReportDays(ctx, base))
	require.NoError(t, db.Create(&Log{UserId: 7, Type: LogTypeConsume, CreatedAt: start + 1, Quota: 10}).Error)
	require.NoError(t, DiscoverLateBillingReportDays(ctx, base))
	require.NoError(t, db.First(&pending).Error)
	require.Zero(t, pending.RetryAt)
	require.True(t, pending.CoverageIssue)
	require.NoError(t, CheckMissingDailyReportSource(ctx, scope))
	runScheduledReportFixture(t, start, []DailyReportScope{scope, {Start: start, Kind: DailyReportUsage}}, nil)
	require.NoError(t, db.Model(&dailyReportRetry{}).Count(&n).Error)
	require.Zero(t, n)
}

func TestScheduledReviewInterruptedByRequest(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	setupActiveReportReview(t, db)
	ctx := WithLowPriorityDailyReport(t.Context())
	require.NoError(t, db.Create(&Channel{Id: 21, Name: "test"}).Error)
	logs := make([]Log, 257)
	for i := range logs {
		logs[i] = Log{UserId: 7, ChannelId: 21, TokenId: 1, ModelName: "example", Type: LogTypeConsume, Quota: 50, CreatedAt: start + int64(i)}
	}
	require.NoError(t, db.CreateInBatches(&logs, 50).Error)
	scopes := []DailyReportScope{{Start: start, Kind: DailyReportBilling}, {Start: start, Kind: DailyReportUsage}}
	runScheduledReportFixture(t, start, scopes, nil)
	_, err := RunBillingComparison(ctx, "compare", "runner", nil)
	require.NoError(t, err)
	var metrics BillingComparisonMetrics
	registered := false
	interrupted := WithDailyReportBatchExecutor(WithBillingComparisonMetrics(ctx, &metrics), func(batch context.Context, allowPark bool, run func(context.Context) error) error {
		if allowPark && metrics.GuardRows >= 128 && !registered {
			registered = true
			require.False(t, BillingComparisonSnapshotActive())
			require.NotNil(t, BillingReviewResume(batch))
			// A separate delivery writer commits while the immutable reader is parked.
			queued := make(chan error, 1)
			go func() {
				queued <- db.Transaction(func(tx *gorm.DB) error {
					if err := lockReportHeads(tx, []int64{start}); err != nil {
						return err
					}
					return mergeReportSource(tx, billingReportRebuild{Start: start, SourceCheck: true, SourcePage: "pending"})
				})
			}()
			require.NoError(t, <-queued)
			return BillingReviewResume(batch)(batch)
		}
		return run(batch)
	})
	_, err = RunBillingComparison(interrupted, "compare", "runner", nil)
	require.ErrorIs(t, err, errDailyReportSourceChanged)
	require.True(t, registered)
	require.EqualValues(t, 128, metrics.GuardRows)
	var count int64
	require.NoError(t, db.Model(&billingReviewGuard{}).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, db.Model(&billingReportObservation{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	runScheduledReportFixture(t, start, scopes, nil)
	metrics = BillingComparisonMetrics{}
	var resumes int
	resumed := WithDailyReportBatchExecutor(WithBillingComparisonMetrics(ctx, &metrics), func(batch context.Context, allowPark bool, run func(context.Context) error) error {
		if resume := BillingReviewResume(batch); allowPark && resume != nil && metrics.GuardRows > 0 {
			require.NoError(t, resume(batch))
			resumes++
		}
		return run(batch)
	})
	got, err := RunBillingComparison(resumed, "compare", "runner", nil)
	require.NoError(t, err)
	require.Equal(t, ComparisonSaved, got)
	require.Positive(t, resumes)
	assert.EqualValues(t, 257, metrics.DetailRows)
	assert.EqualValues(t, 257, metrics.GuardRows)
	require.NoError(t, db.Model(&billingReportLine{}).Count(&count).Error)
	assert.EqualValues(t, 257, count)
}

func TestScheduledDeliveryWindowAndUrgentRefund(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	ctx := t.Context()
	today := start + 86400
	first := today + 4*3600
	require.NoError(t, db.Create(&Log{UserId: 7, ChannelId: 21, Type: LogTypeConsume, Quota: 50, CreatedAt: start + 1}).Error)
	runScheduledReportFixture(t, start, []DailyReportScope{{Start: start, Kind: DailyReportBilling}, {Start: start, Kind: DailyReportUsage}}, nil)
	require.NoError(t, db.Model(&billingReportHead{}).Where("start=?", start).Update("as_of", first).Error)
	require.NoError(t, db.Model(&usageReportDay{}).Where("start=?", start).Update("as_of", first).Error)
	task := Task{TaskID: "ordinary", UserId: 7, Status: TaskStatusSuccess, FinishTime: start + 1}
	require.NoError(t, db.Create(&task).Error)
	delivery := TaskBillingDelivery{TaskRowID: task.ID, Event: "complete", CreatedAt: start + 2, DeliveredAt: first + 1, AfterQuota: 50}
	require.NoError(t, db.Create(&delivery).Error)
	day, _, _, _, err := NextDailyReportDay(ctx, today, first+2)
	require.NoError(t, err)
	assert.NotEqual(t, start, day)
	require.NoError(t, DiscoverLateBillingReportDays(ctx, today))
	require.NoError(t, db.Create(&Log{UserId: 7, Type: LogTypeConsume, CreatedAt: start + 3, Quota: 20}).Error)
	require.NoError(t, DiscoverLateBillingReportDays(ctx, today))
	var pending billingReportRebuild
	require.NoError(t, db.First(&pending).Error)
	assert.Equal(t, reportReviewAt(start), pending.CheckAfter)
	require.NoError(t, db.Create(&Log{UserId: 7, Type: LogTypeRefund, CreatedAt: start + 4, Quota: 5}).Error)
	require.NoError(t, DiscoverLateBillingReportDays(ctx, today))
	day, rev, due, only, err := NextDailyReportDay(ctx, today, first+3)
	require.NoError(t, err)
	require.True(t, due && !only)
	assert.Equal(t, start, day)
	assert.Equal(t, pending.RequestedAt, rev)
}

func TestScheduledLegacyRequestMigration(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	// Recreate the prior table shape only in the empty, isolated fixture.
	require.NoError(t, db.Migrator().RenameTable(&billingReportRebuild{}, "unused_new_requests"))
	type legacyRequest struct {
		Start       int64 `gorm:"primaryKey;autoIncrement:false"`
		RequestedAt int64
		SourceCheck bool
	}
	require.NoError(t, db.Table("billing_report_rebuilds").AutoMigrate(&legacyRequest{}))
	require.NoError(t, db.Table("billing_report_rebuilds").Create(&legacyRequest{Start: start, RequestedAt: 19, SourceCheck: true}).Error)
	for range 2 {
		require.NoError(t, MigrateDailyReports(db))
	}
	today := start + 50*86400
	day, rev, due, only, err := NextDailyReportDay(t.Context(), today, today)
	require.NoError(t, err)
	require.True(t, due && !only)
	assert.Equal(t, start, day)
	assert.EqualValues(t, 19, rev)
	scopes := []DailyReportScope{{Start: start, Kind: DailyReportBilling}, {Start: start, Kind: DailyReportUsage}}
	revisions, err := DailyReportRebuildRevisions(t.Context(), scopes)
	require.NoError(t, err)
	assert.True(t, revisions[start].SourceCheck)
	require.NoError(t, mergeReportSource(db, billingReportRebuild{Start: start, RequestedAt: 20, SourceCheck: true, SourcePage: "new"}))
	var pending billingReportRebuild
	require.NoError(t, db.First(&pending).Error)
	assert.EqualValues(t, 20, pending.FollowupAt)
}

func TestScheduledSummaryRepairAndChargeVeto(t *testing.T) {
	db, day, _ := setupBillingReportTest(t)
	require.NoError(t, db.Create(&Channel{Id: 21, Name: "fixture"}).Error)
	require.NoError(t, db.Create(&Log{UserId: 7, ChannelId: 21, TokenId: 7, Type: LogTypeConsume, CreatedAt: day + 1, Quota: 10, ModelName: "fixture"}).Error)
	scopes := []DailyReportScope{{Start: day, Kind: DailyReportBilling}, {Start: day, Kind: DailyReportUsage}}
	runScheduledReportFixture(t, day, scopes, nil)
	var old billingReportHead
	require.NoError(t, db.First(&old).Error)
	require.NoError(t, db.Model(&billingReportCustomerDay{}).Where("generation=?", old.Generation).Update("summary", "{}").Error)
	runScheduledReportFixture(t, day, scopes, nil)
	var repaired billingReportHead
	require.NoError(t, db.First(&repaired).Error)
	require.NotEqual(t, old.Generation, repaired.Generation)
	runScheduledReportFixture(t, day, scopes, nil)
	require.NoError(t, db.Model(&Log{}).Where("user_id=?", 7).Update("quota", 11).Error)
	for range 2 {
		ctx := WithScheduledReportRechecks(StageDailyReport(WithLowPriorityDailyReport(t.Context())))
		require.ErrorIs(t, BuildBillingReportDay(ctx, day, "billing-test", "runner", nil, nil), errDailyReportCoverageDecreased)
	}
	var count int64
	for _, table := range []any{&billingReportLine{}, &billingReportGeneration{}, &billingReportCustomerDay{}} {
		require.NoError(t, db.Model(table).Count(&count).Error)
		assert.EqualValues(t, 2, count)
	}
	require.NoError(t, db.Model(&dailyReportStage{}).Count(&count).Error)
	assert.Zero(t, count)
}
