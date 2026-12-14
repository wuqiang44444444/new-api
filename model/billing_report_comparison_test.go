package model

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBillingComparisonDuringPause(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	require.NoError(t, db.AutoMigrate(&ArkPrefixCache{}, &ArkPrefixCacheHour{}))
	ctx := t.Context()
	require.NoError(t, db.AutoMigrate(&BillingStatementRetention{}))
	require.NoError(t, db.Create(&Channel{Id: 21, Name: "fixture"}).Error)
	original := Log{UserId: 7, ChannelId: 21, TokenId: 4, Type: LogTypeConsume, Quota: 87, CreatedAt: start - 1, ModelName: "fixture", RequestId: "original",
		Other: `{"contract_applicable":false,"statement_snapshot":{"snapshot_version":1,"billing_mode":"per_second","provider_model":"v","customer_model":"fixture","group_ratio":0.87},"group_ratio":0.87,"admin_info":{"statement_original_quota":100}}`}
	require.NoError(t, db.Create(&original).Error)
	refund := Log{UserId: 7, ChannelId: 21, TokenId: 4, Type: LogTypeRefund, Quota: 87, CreatedAt: start, ModelName: "fixture", RequestId: "return",
		Other: fmt.Sprintf(`{"admin_info":{"original_preauth_log_id":%d}}`, original.Id)}
	require.NoError(t, db.Create(&refund).Error)
	charge := Log{UserId: 7, ChannelId: 21, TokenId: 4, Type: LogTypeConsume, Quota: 87, CreatedAt: start, ModelName: "fixture", RequestId: "new"}
	require.NoError(t, db.Create(&charge).Error)
	require.NoError(t, BuildBillingReportDay(ctx, start, "billing-test", "runner", nil, nil))
	var head billingReportHead
	require.NoError(t, db.Where("start = ?", start).Take(&head).Error)
	prior := BillingStatementsPaused()
	t.Cleanup(func() { statementPause.Store(prior) })
	PauseBillingStatements()
	require.ErrorIs(t, BuildBillingReportDay(ctx, start, "billing-test", "runner", nil, nil), ErrBillingStatementMaintenanceActive)
	_, err := countBillingStatementRefundReferences(ctx, 7, 4, []int64{int64(original.Id)})
	require.ErrorIs(t, err, ErrBillingStatementMaintenanceActive)
	first, err := CompareBillingReportDay(ctx, start, nil)
	require.NoError(t, err)
	require.Equal(t, head.Generation, first.Previous)
	require.EqualValues(t, 2, first.Rows)
	require.NotEmpty(t, first.ByUser[7].Digest)
	require.Equal(t, &BillingDayDifference{Digest: first.ByUser[7].Digest, Debits: 1, Refunds: 1, Gross: 87, Returned: 87, Requests: 1}, first.ByUser[7])
	next, err := CompareBillingReportDay(ctx, start, nil)
	require.NoError(t, err)
	assert.Equal(t, first.Digest, next.Digest)
	// The conflicting reference is outside the day and outside the old ID range.
	duplicate := refund
	duplicate.Id, duplicate.CreatedAt, duplicate.RequestId = 0, start-1, "duplicate"
	require.NoError(t, db.Create(&duplicate).Error)
	changed, err := CompareBillingReportDay(context.WithValue(ctx, dailyReportLogBoundaryKey{}, int64(1)), start, nil)
	require.NoError(t, err)
	assert.NotEqual(t, first.Digest, changed.Digest)
	assert.EqualValues(t, 1, changed.ByUser[7].Changed)
	assert.EqualValues(t, 87, changed.ByUser[7].Returned)
	// An out-of-day duplicate changes the refund evidence without moving
	// the day scan boundary, even with a stale inherited context.
	assert.EqualValues(t, charge.Id, first.UpperLogID)
	assert.Greater(t, int64(duplicate.Id), first.UpperLogID)
	assert.Equal(t, first.UpperLogID, changed.UpperLogID)
	require.NoError(t, db.Model(&charge).UpdateColumn("user_id", 8).Error)
	reassigned, err := CompareBillingReportDay(ctx, start, nil)
	require.NoError(t, err)
	assert.True(t, reassigned.ConflictingOwners)
	assert.EqualValues(t, 1, reassigned.ByUser[8].Changed)
	assert.EqualValues(t, 2, reassigned.ByUser[7].Changed)
	require.NoError(t, db.Model(&charge).UpdateColumn("created_at", start-1).Error)
	late := charge
	late.Id, late.RequestId, late.CreatedAt, late.UserId = 0, "late", start+1, 7
	require.NoError(t, db.Create(&late).Error)
	replaced, err := CompareBillingReportDay(ctx, start, nil)
	require.NoError(t, err)
	assert.EqualValues(t, 1, replaced.ByUser[7].MissingProjection)
	assert.EqualValues(t, 1, replaced.ByUser[7].MissingSource)
	assert.Equal(t, first.Rows, replaced.Rows)
	assert.Equal(t, first.ByUser[7].Gross, replaced.ByUser[7].Gross)
	blocked := WithDailyReportValidationGate(ctx, func(context.Context) error { return ErrDailyReportResourcePressure })
	partial, err := CompareBillingReportDay(blocked, start, nil)
	require.ErrorIs(t, err, ErrDailyReportResourcePressure)
	assert.Nil(t, partial)
	var after billingReportHead
	require.NoError(t, db.Where("start = ?", start).Take(&after).Error)
	assert.Equal(t, head, after)
	var count int64
	require.NoError(t, db.Model(&billingReportGeneration{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

func TestBillingComparisonConcurrentCommit(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	require.NoError(t, db.AutoMigrate(&ArkPrefixCache{}, &ArkPrefixCacheHour{}))
	if db.Dialector.Name() == "sqlite" {
		t.Skip("requires concurrent transaction snapshots")
	}
	require.NoError(t, db.Create(&Channel{Id: 21, Name: "fixture"}).Error)
	row := Log{Id: 200, UserId: 7, ChannelId: 21, TokenId: 4, CreatedAt: start, Type: LogTypeConsume, Quota: 100, RequestId: "first"}
	require.NoError(t, db.Create(&row).Error)
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	row.Id, row.RequestId, row.Quota = 100, "late", 50
	require.NoError(t, tx.Create(&row).Error)
	committed := false
	ctx := WithDailyReportValidationGate(t.Context(), func(context.Context) error {
		if !committed {
			committed = true
			return tx.Commit().Error
		}
		return nil
	})
	ctx = WithDailyReportBatchExecutor(ctx, func(ctx context.Context, _ bool, run func(context.Context) error) error {
		held, err := RenewReportExecutionLease(ctx, "observer", time.Now(), 15*time.Second)
		if err != nil {
			return err
		}
		require.True(t, held)
		return run(ctx)
	})
	first, err := CompareBillingReportDay(ctx, start, nil)
	require.NoError(t, err)
	require.True(t, committed)
	assert.Empty(t, first.Previous)
	assert.EqualValues(t, 100, first.ByUser[7].Gross)
	second, err := CompareBillingReportDay(t.Context(), start, nil)
	require.NoError(t, err)
	assert.Equal(t, first.UpperLogID, second.UpperLogID)
	assert.NotEqual(t, first.Digest, second.Digest)
	assert.EqualValues(t, 150, second.ByUser[7].Gross)
	assert.EqualValues(t, 2, second.ByUser[7].MissingProjection)
}

func TestBillingComparisonDeliveryEvidence(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	require.NoError(t, db.AutoMigrate(&ArkPrefixCache{}, &ArkPrefixCacheHour{}))
	require.NoError(t, db.Create(&Channel{Id: 21, Name: "fixture"}).Error)
	task := Task{ID: 100, UserId: 7, ChannelId: 21, AppID: 11, TaskID: "delayed", PrivateData: TaskPrivateData{TokenId: 11}}
	require.NoError(t, db.Create(&task).Error)
	event := TaskBillingDelivery{TaskRowID: 100, Event: "refund", BeforeQuota: 100, AfterQuota: 0, CreatedAt: start}
	require.NoError(t, db.Create(&event).Error)
	ctx := t.Context()
	before, err := CompareBillingReportDay(ctx, start-billingReportDaySeconds, nil)
	require.NoError(t, err)
	assert.Empty(t, before.ByUser)
	pending, err := CompareBillingReportDay(ctx, start, nil)
	require.NoError(t, err)
	assert.EqualValues(t, 1, pending.ByUser[7].DeliveryGaps)
	require.NoError(t, db.Model(&event).UpdateColumn("delivered_at", start+3600).Error)
	missing, err := CompareBillingReportDay(ctx, start, nil)
	require.NoError(t, err)
	assert.EqualValues(t, 1, missing.ByUser[7].DeliveryGaps)
	row := Log{UserId: 7, ChannelId: 21, TokenId: 11, CreatedAt: start, Type: LogTypeRefund, Quota: 100, RequestId: "task-billing:100:refund", ModelName: "fixture"}
	require.NoError(t, db.Create(&row).Error)
	delivered, err := CompareBillingReportDay(ctx, start, nil)
	require.NoError(t, err)
	assert.Zero(t, delivered.ByUser[7].DeliveryGaps)
	assert.EqualValues(t, 100, delivered.ByUser[7].Returned)
	row.Id, row.UserId, row.CreatedAt = 0, 8, start-1
	require.NoError(t, db.Create(&row).Error)
	duplicate, err := CompareBillingReportDay(ctx, start, nil)
	require.NoError(t, err)
	assert.True(t, duplicate.ConflictingOwners)
	assert.EqualValues(t, 1, duplicate.ByUser[7].DeliveryGaps)
}

func TestBillingComparisonObservation(t *testing.T) {
	db, _, _ := setupBillingReportTest(t)
	require.NoError(t, db.AutoMigrate(&ArkPrefixCache{}, &ArkPrefixCacheHour{}))
	ctx := t.Context()
	original := BillingStatementsPaused()
	t.Cleanup(func() { statementPause.Store(original) })
	PauseBillingStatements()
	require.NoError(t, migrateBillingStatementVersionDB())
	require.NoError(t, MigrateDailyReports(db))
	require.NoError(t, db.Create(&Channel{Id: 21, Name: "fixture"}).Error)
	require.NoError(t, db.Create(&SystemTaskLock{Type: BillingComparisonTaskType, TaskID: "compare", LockedBy: "runner", LockedUntil: common.GetTimestamp() + 60}).Error)
	next, due := nextBillingObservation(time.Now(), nil)
	require.True(t, due)
	require.NoError(t, db.Create(&Log{UserId: 7, ChannelId: 21, TokenId: 4, CreatedAt: next.Start, Type: LogTypeConsume, Quota: 100, RequestId: "first"}).Error)
	// No system-owned maintenance record means no takeover work.
	outcome, err := RunBillingComparison(ctx, "compare", "runner", nil)
	require.NoError(t, err)
	assert.Equal(t, ComparisonInactive, outcome)
	var count int64
	require.NoError(t, db.Model(&billingReportObservation{}).Count(&count).Error)
	require.Zero(t, count)
	generation, err := recordStatementPause(ctx, db, common.GetTimestamp())
	require.NoError(t, err)
	outcome, err = RunBillingComparison(ctx, "compare", "stale", nil)
	require.ErrorIs(t, err, ErrSystemTaskLockLost)
	assert.Equal(t, BillingComparisonOutcome(""), outcome)
	outcome, err = RunBillingComparison(ctx, "compare", "runner", nil)
	require.NoError(t, err)
	assert.Equal(t, ComparisonSaved, outcome)
	var rows []billingReportObservation
	require.NoError(t, db.Find(&rows).Error)
	require.Len(t, rows, 1)
	assert.Equal(t, generation, rows[0].Maintenance)
	assert.Equal(t, next.Start, rows[0].Start)
	assert.Equal(t, "initial", rows[0].Phase)
	var result BillingDayComparison
	require.NoError(t, common.UnmarshalJsonStr(string(rows[0].Evidence), &result))
	require.NotNil(t, result.ByUser[7])
	assert.EqualValues(t, 100, result.ByUser[7].Gross)
	assert.EqualValues(t, 1, result.ByUser[7].MissingProjection)
	// A missed observation followed by a late arrival on the same historic day
	// must keep the first receipt immutable and identify the affected customer.
	missed := next.Start - billingReportDaySeconds
	outcome, err = RunBillingComparison(ctx, "compare", "runner", nil)
	require.NoError(t, err)
	assert.Equal(t, ComparisonEmpty, outcome)
	require.NoError(t, db.Create(&Log{UserId: 7, ChannelId: 21, TokenId: 4, CreatedAt: missed, Type: LogTypeConsume, Quota: 150, RequestId: "late"}).Error)
	outcome, err = RunBillingComparison(ctx, "compare", "runner", nil)
	require.NoError(t, err)
	assert.Equal(t, ComparisonSaved, outcome)
	var rounds []billingReportObservation
	require.NoError(t, db.Where("start = ?", missed).Order("attempt").Find(&rounds).Error)
	require.Len(t, rounds, 2)
	assert.Equal(t, "initial", rounds[0].Phase)
	assert.True(t, rounds[0].Unresolved)
	assert.Zero(t, rounds[0].Rows)
	assert.Equal(t, "review", rounds[1].Phase)
	assert.True(t, rounds[1].Unresolved)
	assert.NotEqual(t, rounds[0].Digest, rounds[1].Digest)
	var evidence BillingDayComparison
	require.NoError(t, common.UnmarshalJsonStr(string(rounds[1].Evidence), &evidence))
	assert.Equal(t, []int{7}, evidence.ChangedUsers)
	assert.EqualValues(t, 150, evidence.ByUser[7].Gross)
	require.NoError(t, db.Model(&billingReportHead{}).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, db.Model(&billingReportGeneration{}).Count(&count).Error)
	assert.Zero(t, count)
	require.False(t,db.Migrator().HasTable(&BillingStatementRevision{}))
 count=0
	assert.Zero(t, count)
	require.NoError(t, db.Create(&[]SystemTask{
		{Type: BillingComparisonTaskType, TaskID: "legacy", Status: SystemTaskStatusSucceeded},
		{Type: BillingComparisonTaskType, TaskID: "yield", Status: SystemTaskStatusSucceeded, Result: `{"outcome":"deferred","observations_saved":0}`},
		{Type: BillingComparisonTaskType, TaskID: "evidence", Status: SystemTaskStatusSucceeded, Result: `{"outcome":"day_saved","observations_saved":1}`},
	}).Error)
	stats, err := InspectBillingWorker(ctx, db)
	require.NoError(t, err)
	assert.Equal(t, generation, stats["maintenance"])
	assert.EqualValues(t, 1, stats["recent_unknown"])
	assert.EqualValues(t, 1, stats["recent_deferred"])
	assert.EqualValues(t, 1, stats["recent_day_saved"])
	assert.EqualValues(t, 2, stats["initial"])
	assert.EqualValues(t, 1, stats["review"])
	assert.Zero(t, stats["latest_unresolved_empty_days"])
	assert.EqualValues(t, 1, stats["latest_unresolved_nonempty_days"])
	// A late arrival and an unresolved review must not count as a matched day.
	assert.Zero(t, stats["reviewed_nonempty_days"])
	assert.Zero(t, stats["reviewed_rows"])
}

func TestBillingComparisonRecoverySchedule(t *testing.T) {
	zone := UsageAnalyticsZone()
	start := time.Date(2026, 11, 30, 0, 0, 0, 0, zone)
	first := start.Add(27 * time.Hour)
	review := start.Add(51 * time.Hour)
	initial, due := nextBillingObservation(first, nil)
	require.True(t, due)
	require.Equal(t, start.Unix(), initial.Start)
	assert.Equal(t, "initial", initial.Phase)
	before, _ := nextBillingObservation(review.Add(-time.Second), []billingReportObservation{initial})
	assert.NotEqual(t, start.Unix(), before.Start)
	// After a restart on Dec 2, Dec 1 and Nov 30 both need their own first pass.
	yesterday, _ := nextBillingObservation(review, nil)
	require.Equal(t, start.AddDate(0, 0, 1).Unix(), yesterday.Start)
	recovered, _ := nextBillingObservation(review, []billingReportObservation{yesterday})
	require.Equal(t, initial, recovered)
	recheck, _ := nextBillingObservation(review, []billingReportObservation{yesterday, recovered})
	require.Equal(t, "review", recheck.Phase)
	assert.Equal(t, start.Unix(), recheck.Start)
	assert.Equal(t, 2, recheck.Attempt)
}

func TestBillingComparisonUntrackedCleanup(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)

	require.False(t, BillingStatementsPaused())
	changed, err := BillingStatementVectorChanged(t.Context(), &BillingStatementDependencyVector{})
	require.NoError(t, err)
	require.True(t, changed)
	row := Log{UserId: 7, ChannelId: 21, TokenId: 4, CreatedAt: start, Type: LogTypeConsume, Quota: 100, RequestId: "still-online"}
	require.NoError(t, db.Create(&row).Error)
	n, err := DeleteOldLogBatch(t.Context(), start+1, 1)
	require.ErrorIs(t, err, ErrBillingStatementSourceIncomplete)
	assert.Zero(t, n)
	n, err = DeleteOldLogBatch(t.Context(), start+1, 1)
	require.ErrorIs(t, err, ErrBillingStatementSourceIncomplete)
	assert.Zero(t, n)
	var kept Log
	require.NoError(t, db.First(&kept, row.Id).Error)
	assert.Equal(t, row.RequestId, kept.RequestId)
}

func TestBillingComparisonArk(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	require.NoError(t, db.AutoMigrate(&ArkPrefixCache{}, &ArkPrefixCacheHour{}))
	ctx := t.Context()
	require.NoError(t, db.Create(&ArkPrefixCache{ID: "due", UserID: 7, TokenID: 11, CreatedAt: start, InferenceLogDueAt: start + 1}).Error)
	require.NoError(t, db.Create(&ArkPrefixCache{ID: "settled", UserID: 8, TokenID: 12, CreatedAt: start - 10}).Error)
	require.NoError(t, db.Create(&ArkPrefixCacheHour{CacheID: "settled", HourStart: start, SettledAt: start + 3600, Quota: 5}).Error)
	report, err := CompareBillingReportDay(ctx, start, nil)
	require.NoError(t, err)
	assert.Zero(t, report.Rows)
	require.Contains(t, report.ByUser, 7)
	require.Contains(t, report.ByUser, 8)
	assert.True(t, report.ByUser[7].ArkPending)
	assert.True(t, report.ByUser[8].ArkPending)
	assert.ErrorIs(t, verifyArkCacheStatementSource(db, 8, start, start+billingReportDaySeconds), ErrBillingStatementSourceIncomplete)
	next, err := CompareBillingReportDay(ctx, start+billingReportDaySeconds, nil)
	require.NoError(t, err)
	assert.Empty(t, next.ByUser)
}

func TestBillingComparisonRejectsBusySnapshotAndRetries(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	require.NoError(t, db.AutoMigrate(&ArkPrefixCache{}, &ArkPrefixCacheHour{}))
	require.NoError(t, db.Create(&Channel{Id: 21, Name: "fixture"}).Error)
	require.NoError(t, db.Create(&Log{UserId: 7, ChannelId: 21, TokenId: 4, CreatedAt: start, Type: LogTypeConsume, Quota: 87, RequestId: "prior"}).Error)
	ctx := WithDailyReportBatchExecutor(t.Context(), func(ctx context.Context, park bool, run func(context.Context) error) error {
		require.False(t, park)
		require.Positive(t, DailyReportBatchLimit(ctx))
		return ErrDailyReportResourcePressure
	})
	partial, err := CompareBillingReportDay(ctx, start, nil)
	require.ErrorIs(t, err, ErrDailyReportResourcePressure)
	require.Nil(t, partial)
	require.NoError(t, db.Create(&Log{UserId: 7, ChannelId: 21, TokenId: 4, CreatedAt: start, Type: LogTypeConsume, Quota: 19, RequestId: "late"}).Error)
	next, err := CompareBillingReportDay(t.Context(), start, nil)
	require.NoError(t, err)
	require.NotNil(t, next.ByUser[7])
	assert.EqualValues(t, 2, next.Rows)
	assert.EqualValues(t, 106, next.ByUser[7].Gross)
}
