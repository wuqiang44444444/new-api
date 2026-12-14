package model

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type restorationFixture struct {
	db     *gorm.DB
	start  int64
	date   string
	scopes []DailyReportScope
	bill   billingReportHead
	usage  usageReportDay
}

func setupRestoration(t *testing.T) restorationFixture {
	t.Helper()
	db, start, _ := setupBillingReportTest(t)
	require.NoError(t, db.AutoMigrate(&BillingStatementRetention{}))
	marker := BillingStatementRetention{UserId: 7, PeriodStart: start, Status: BillingStatementRetentionPartial}
	require.NoError(t, db.Create(&marker).Error)
	require.NoError(t, db.Create(&Log{UserId: 7, TokenId: 3, ChannelId: 21, CreatedAt: start + 10, Type: LogTypeConsume, Quota: 40, ModelName: "test"}).Error)
	f := restorationFixture{db: db, start: start, date: time.Unix(start, 0).In(UsageAnalyticsZone()).Format(time.DateOnly), scopes: []DailyReportScope{{Start: start, Kind: DailyReportBilling}, {Start: start, Kind: DailyReportUsage}}}
	require.NoError(t, BuildUsageReportDay(t.Context(), f.date, "billing-test", "runner", nil))
	require.NoError(t, BuildBillingReportDay(t.Context(), start, "billing-test", "runner", nil, nil))
	require.NoError(t, db.First(&f.bill).Error)
	require.NoError(t, db.First(&f.usage).Error)
	require.True(t, f.usage.Incomplete)
	require.NoError(t, db.Where("period_start=?", start).Delete(&marker).Error)
	return f
}

func (f restorationFixture) prepare(t *testing.T) (context.Context, map[int64]DailyReportRebuildRevision, error) {
	t.Helper()
	revisions, err := DailyReportRebuildRevisions(t.Context(), f.scopes)
	require.NoError(t, err)
	ctx, err := WithDailyReportLogBoundary(WithScheduledReportRechecks(StageDailyReport(WithLowPriorityDailyReport(t.Context()))))
	require.NoError(t, err)
	ctx = WithDailyReportRebuildRevisions(ctx, revisions)
	ctx, err = PrepareDailyReportRestoration(ctx, f.start, f.scopes, nil)
	return ctx, revisions, err
}

func TestRestorationReusesPublishedPair(t *testing.T) {
	f := setupRestoration(t)
	db := f.db
	today := f.start + 120*86400
	cursor := billingReportSourceCursor{ID: billingReportReplayCursorID, OriginalReplayVersion: CustomerOriginalReplayVersion, DetailProjectionVersion: CustomerBillingDetailProjectionVersion}
	require.NoError(t, db.Create(&cursor).Error)
	found, err := DiscoverCustomerOriginalReplayDays(t.Context(), today, today)
	require.NoError(t, err)
	require.True(t, found)
	ctx, revisions, err := f.prepare(t)
	require.NoError(t, err)
	require.True(t, revisions[f.start].SourceCheck)
	ready, err := DailyReportStagesReady(ctx, f.scopes, revisions[f.start].RequestedAt)
	require.NoError(t, err)
	require.Equal(t, []bool{true, true}, ready)
	require.ErrorIs(t, PublishScheduledDailyReport(ctx, f.scopes, "billing-test", "expired", f.start, revisions), ErrSystemTaskLockLost)
	ctx, revisions, err = f.prepare(t)
	require.NoError(t, err)
	require.NoError(t, PublishScheduledDailyReport(ctx, f.scopes, "billing-test", "runner", f.start, revisions))
	var bill billingReportGeneration
	var usage usageReportDay
	require.NoError(t, db.Where("id=?", f.bill.Generation).Take(&bill).Error)
	require.NoError(t, db.First(&usage).Error)
	assert.False(t, bill.Incomplete)
	assert.False(t, usage.Incomplete)
	assert.Equal(t, f.usage.Generation, usage.Generation)
	assert.Positive(t, usage.CheckedAt)
	assert.Equal(t, f.usage.AsOf, usage.AsOf)
	period, err := ResolveUsageAnalyticsPeriod(UsageAnalyticsPeriodDay, f.date, time.Now().Unix())
	require.NoError(t, err)
	pinned, err := reportDayHeads(ctx, period, []UsageReportDayReference{{Start: f.start, Generation: f.usage.Generation}})
	require.NoError(t, err)
	require.Len(t, pinned, 1)
	assert.False(t, pinned[0].Incomplete)
	assert.Equal(t, f.usage.AsOf, pinned[0].AsOf)
	var n int64
	for _, table := range []any{&billingReportGeneration{}, &billingReportLine{}} {
		require.NoError(t, db.Model(table).Count(&n).Error)
		assert.EqualValues(t, 1, n)
	}
	for _, table := range []any{&dailyReportStage{}, &billingReportRebuild{}, &dailyReportRetry{}} {
		require.NoError(t, db.Model(table).Count(&n).Error)
		assert.Zero(t, n)
	}
	receipt := make([]dailyReportStage, 0, 2)
	for _, scope := range f.scopes {
		stage := rechecksFor(ctx, f.start)[scope]
		stage.restoration = restorationFor(ctx, scope)
		receipt = append(receipt, stage)
	}
	assert.True(t, confirmDailyReportPublication(db, receipt, nil, nil))
	require.NoError(t, db.Model(&usage).Update("incomplete", true).Error)
	assert.False(t, confirmDailyReportPublication(db, receipt, nil, nil))
}

func TestRestorationKeepsUnmatchedRefundIncomplete(t *testing.T) {
	f := setupRestoration(t)
	db := f.db
	task := Task{TaskID: "refund", UserId: 7, Status: TaskStatusSuccess, FinishTime: f.start + 1}
	require.NoError(t, db.Create(&task).Error)
	refund := TaskBillingDelivery{TaskRowID: task.ID, BeforeQuota: 100, AfterQuota: 80, CreatedAt: f.start + 20, DeliveredAt: f.start + 21, Event: "customer_refund"}
	require.NoError(t, db.Create(&refund).Error)
	runScheduledReportFixture(t, f.start, f.scopes, nil)
	var head billingReportHead
	require.NoError(t, db.First(&head).Error)
	assert.Equal(t, f.bill.Generation, head.Generation)
	var retryCount int64
	require.NoError(t, db.Model(&dailyReportRetry{}).Count(&retryCount).Error)
	assert.Zero(t, retryCount)
	var current usageReportDay
	require.NoError(t, db.First(&current).Error)
	assert.True(t, current.Incomplete)
	period, err := ResolveUsageAnalyticsPeriod("day", f.date, time.Now().Unix())
	require.NoError(t, err)
	pinned, err := reportDayHeads(t.Context(), period, []UsageReportDayReference{{Start: f.start, Generation: current.Generation}})
	require.NoError(t, err)
	require.Len(t, pinned, 1)
	assert.True(t, pinned[0].Incomplete)
	var n int64
	require.NoError(t, db.Model(&dailyReportStage{}).Count(&n).Error)
	assert.Zero(t, n)
	require.NoError(t, db.Model(&billingReportGeneration{}).Where("incomplete=?", true).Count(&n).Error)
	assert.EqualValues(t, 1, n)
}

func TestRestorationRespectsCleanupAndLiveMonth(t *testing.T) {
	f := setupRestoration(t)
	db := f.db
	require.NoError(t, db.Create(&SystemTask{Type: SystemTaskTypeLogCleanup, TaskID: "cleanup", Status: SystemTaskStatusFailed, Payload: fmt.Sprintf(`{"target_timestamp":%d}`, f.start+86400)}).Error)
	runScheduledReportFixture(t, f.start, f.scopes, nil)
	var retained billingReportGeneration
	require.NoError(t, db.Where("id=?", f.bill.Generation).Take(&retained).Error)
	assert.True(t, retained.Incomplete)
	require.NoError(t, db.Model(&billingReportGeneration{}).Where("id=?", f.bill.Generation).Updates(map[string]any{"historical_source": dailyReportSourceDetails, "historical_coverage_complete": true}).Error)
	require.NoError(t, db.Model(&f.usage).Updates(map[string]any{"historical_source": dailyReportSourceSummary, "historical_meter_version": usageReportMeterVersion, "historical_coverage_complete": true}).Error)
	ctx, revisions, err := f.prepare(t)
	require.NoError(t, err)
	marker := BillingStatementRetention{UserId: 7, PeriodStart: f.start, Status: BillingStatementRetentionPartial}
	require.NoError(t, db.Create(&marker).Error)
	require.ErrorIs(t, PublishScheduledDailyReport(ctx, f.scopes, "billing-test", "runner", f.start, revisions), errDailyReportSourceChanged)
	_, _, err = f.prepare(t)
	require.ErrorIs(t, err, errDailyReportCoverageDecreased)
	require.NoError(t, db.Where("period_start=?", f.start).Delete(&marker).Error)
	ctx, revisions, err = f.prepare(t)
	require.NoError(t, err)
	require.NoError(t, PublishScheduledDailyReport(ctx, f.scopes, "billing-test", "runner", f.start, revisions))
	var bill billingReportGeneration
	var usage usageReportDay
	require.NoError(t, db.First(&bill).Error)
	require.NoError(t, db.First(&usage).Error)
	assert.False(t, bill.Incomplete)
	assert.Empty(t, bill.HistoricalSource)
	assert.False(t, usage.Incomplete)
	assert.Empty(t, usage.HistoricalSource)
}

func TestRestorationOnlyReplacesChangedBill(t *testing.T) {
	f := setupRestoration(t)
	require.NoError(t, f.db.Model(&Log{}).Where("user_id=?", 7).UpdateColumn("token_name", "new").Error)
	ctx, revisions, err := f.prepare(t)
	require.NoError(t, err)
	ready, err := DailyReportStagesReady(ctx, f.scopes, 0)
	require.NoError(t, err)
	require.Equal(t, []bool{false, true}, ready)
	require.NoError(t, BuildBillingReportDay(ctx, f.start, "billing-test", "runner", nil, nil))
	require.NoError(t, PublishScheduledDailyReport(ctx, f.scopes, "billing-test", "runner", f.start, revisions))
	var current billingReportHead
	var usage usageReportDay
	require.NoError(t, f.db.First(&current).Error)
	require.NoError(t, f.db.First(&usage).Error)
	assert.NotEqual(t, f.bill.Generation, current.Generation)
	assert.Equal(t, f.usage.Generation, usage.Generation)
	assert.False(t, usage.Incomplete)
}

func TestRestorationRepairsUsageRankingOnly(t *testing.T) {
	f := setupRestoration(t)
	require.NoError(t, f.db.Model(&usageReportRank{}).Where("generation=? AND kind=?", f.usage.Generation, "model").Update("calls", 8).Error)
	ctx, revisions, err := f.prepare(t)
	require.NoError(t, err)
	ready, err := DailyReportStagesReady(ctx, f.scopes, 0)
	require.NoError(t, err)
	require.Equal(t, []bool{true, false}, ready)
	require.NoError(t, BuildUsageReportDay(ctx, f.date, "billing-test", "runner", nil))
	require.NoError(t, PublishScheduledDailyReport(ctx, f.scopes, "billing-test", "runner", f.start, revisions))
	var usage usageReportDay
	var bill billingReportHead
	require.NoError(t, f.db.First(&usage).Error)
	require.NoError(t, f.db.First(&bill).Error)
	assert.Equal(t, f.bill.Generation, bill.Generation)
	assert.NotEqual(t, f.usage.Generation, usage.Generation)
	var rank usageReportRank
	require.NoError(t, f.db.Where("generation=? AND kind=?", usage.Generation, "model").Take(&rank).Error)
	assert.EqualValues(t, 1, rank.Calls)
}

func TestRestorationRejectsChangesBeforePublication(t *testing.T) {
	f := setupRestoration(t)
	ctx, revisions, err := f.prepare(t)
	require.NoError(t, err)
	require.NoError(t, f.db.Model(&Log{}).Where("user_id=?", 7).UpdateColumn("quota", 100).Error)
	require.Error(t, PublishScheduledDailyReport(ctx, f.scopes, "billing-test", "runner", f.start, revisions))
	require.NoError(t, f.db.Model(&Log{}).Where("user_id=?", 7).UpdateColumn("quota", 40).Error)
	ctx, revisions, err = f.prepare(t)
	require.NoError(t, err)
	guard := billingReviewGuard{Start: f.start, UserID: 7, ReviewedGeneration: f.bill.Generation}
	require.NoError(t, f.db.Create(&guard).Error)
	require.ErrorIs(t, PublishScheduledDailyReport(ctx, f.scopes, "billing-test", "runner", f.start, revisions), errDailyReportSourceChanged)
	require.NoError(t, f.db.Delete(&guard).Error)
	require.NoError(t, f.db.Model(&usageReportDay{}).Where("start=?", f.start).Update("incomplete", false).Error)
	ctx, revisions, err = f.prepare(t)
	require.NoError(t, err)
	require.NoError(t, f.db.Model(&usageReportDayRow{}).Where("generation=? AND user_id=-1", f.usage.Generation).Update("unavailable_at", time.Now().Unix()).Error)
	require.Error(t, PublishScheduledDailyReport(ctx, f.scopes, "billing-test", "runner", f.start, revisions))
	var bill billingReportGeneration
	var usage usageReportDay
	require.NoError(t, f.db.First(&bill).Error)
	require.NoError(t, f.db.First(&usage).Error)
	assert.True(t, bill.Incomplete)
	assert.False(t, usage.Incomplete)
}

func TestRestorationIncludesEarlierRefundDespiteCheckTime(t *testing.T) {
	f := setupRestoration(t)
	db := f.db
	completion := f.start - 86400
	today := f.start + 120*86400
	task := Task{TaskID: "cross-day", UserId: 7, Status: TaskStatusSuccess, FinishTime: completion + 10}
	require.NoError(t, db.Create(&task).Error)
	require.NoError(t, db.Create(&TaskBillingDelivery{TaskRowID: task.ID, BeforeQuota: 100, AfterQuota: 80, CreatedAt: f.start + 10, DeliveredAt: f.start + 20, Event: "customer_refund"}).Error)
	require.NoError(t, db.Create(&usageReportDay{Start: completion, Generation: "older", AsOf: f.start + 60, MeterVersion: usageReportMeterVersion}).Error)
	scopes, err := DailyReportScopes(t.Context(), f.start, today, today, true)
	require.NoError(t, err)
	assert.Contains(t, scopes, DailyReportScope{Start: completion, Kind: DailyReportUsage})
	assert.Contains(t, scopes, DailyReportScope{Start: f.start, Kind: DailyReportBilling})
	require.NoError(t, db.Create(&dailyReportRetry{Start: completion, Kind: DailyReportUsage, RetryAt: today + 100, ReleaseVersion: usageReportMeterVersion, CoverageIssue: true, FailureReason: "coverage"}).Error)
	_, err = DailyReportScopes(t.Context(), f.start, today, today, false)
	require.ErrorIs(t, err, ErrDailyReportDeferred)
}

func TestRestorationCursorYieldsToRetryAndSplitDatabase(t *testing.T) {
	f := setupRestoration(t)
	db := f.db
	today := f.start + 120*86400
	cursor := billingReportSourceCursor{ID: billingReportReplayCursorID, OriginalReplayVersion: CustomerOriginalReplayVersion, DetailProjectionVersion: CustomerBillingDetailProjectionVersion}
	require.NoError(t, db.Create(&cursor).Error)
	require.NoError(t, db.Create(&dailyReportRetry{Start: f.start, Kind: DailyReportUsage, RetryAt: today - 100, ReleaseVersion: usageReportMeterVersion, CoverageIssue: true}).Error)
	older := f.start - 86400
	require.NoError(t, db.Create(&usageReportDay{Start: older, Generation: "older", MeterVersion: usageReportMeterVersion, Incomplete: true}).Error)
	ctx := t.Context()
	found, err := discoverRestoredReportDay(ctx, db, cursor, today, today)
	require.NoError(t, err)
	require.True(t, found)
	require.NoError(t, db.First(&cursor).Error)
	require.Equal(t, f.start, cursor.RestorationBefore)
	split := context.WithValue(ctx, usageReportSourceKey{}, usageReportSource{main: db, logs: db.Session(&gorm.Session{})})
	found, err = discoverRestoredReportDay(split, db, cursor, today, today)
	require.NoError(t, err)
	require.True(t, found)
	require.NoError(t, db.First(&cursor).Error)
	assert.Equal(t, older, cursor.RestorationBefore)
	var n int64
	require.NoError(t, db.Model(&billingReportRebuild{}).Count(&n).Error)
	assert.Zero(t, n)
	_, err = PrepareDailyReportRestoration(WithScheduledReportRechecks(StageDailyReport(split)), f.start, f.scopes, nil)
	require.ErrorIs(t, err, errMissingReportSource)
}

func TestRestorationSkipsArchivedMonth(t *testing.T) {
	db, today, _ := setupBillingReportTest(t)
	if db.Dialector.Name() != "postgres" {
		t.Skip("PostgreSQL archive catalog")
	}
	require.NoError(t, db.AutoMigrate(&monthArchiveRoute{}))
	archived := time.Unix(today, 0).In(UsageAnalyticsZone()).AddDate(0, -5, 0)
	earlier := archived.AddDate(0, -1, 0)
	require.NoError(t, db.Create(&monthArchiveRoute{ArchiveReceipt: ArchiveReceipt{Month: archived.Unix(), Dataset: "logs"}, State: "detached"}).Error)
	for _, day := range []time.Time{archived, earlier} {
		require.NoError(t, db.Create(&usageReportDay{Start: day.Unix(), Generation: day.Format(time.DateOnly), MeterVersion: usageReportMeterVersion, Incomplete: true}).Error)
	}
	cursor := billingReportSourceCursor{ID: billingReportReplayCursorID, OriginalReplayVersion: CustomerOriginalReplayVersion, DetailProjectionVersion: CustomerBillingDetailProjectionVersion}
	require.NoError(t, db.Create(&cursor).Error)
	for range 2 {
		found, err := discoverRestoredReportDay(t.Context(), db, cursor, today, today)
		require.NoError(t, err)
		require.True(t, found)
		require.NoError(t, db.First(&cursor).Error)
	}
	var days []int64
	require.NoError(t, db.Model(&billingReportRebuild{}).Pluck("start", &days).Error)
	assert.Equal(t, []int64{earlier.Unix()}, days)
}

func TestRestorationFinalFailureMarksRefundDate(t *testing.T) {
	f := setupRestoration(t)
	db := f.db
	a, b := f.start-86400, f.start
	ctx := t.Context()
	require.NoError(t, db.Create(&Log{UserId: 7, Type: LogTypeConsume, CreatedAt: a + 25, Quota: 55, ModelName: "test"}).Error)
	task := Task{TaskID: "cross-day", UserId: 7, FinishTime: a + 10, Platform: "video", Status: TaskStatusSuccess}
	require.NoError(t, db.Create(&task).Error)
	delivery := TaskBillingDelivery{TaskRowID: task.ID, Event: "customer_refund", BeforeQuota: 100, AfterQuota: 70, CreatedAt: b + 20, DeliveredAt: b + 21}
	require.NoError(t, db.Create(&delivery).Error)
	require.NoError(t, db.Create(&Log{UserId: 7, Type: LogTypeRefund, CreatedAt: b + 20, Quota: 30, ModelName: "test", RequestId: fmt.Sprintf("task-billing:%d:customer_refund", task.ID)}).Error)
	require.NoError(t, BuildUsageReportDay(ctx, time.Unix(a, 0).In(UsageAnalyticsZone()).Format(time.DateOnly), "billing-test", "runner", nil))
	require.NoError(t, mergeReportSource(db, billingReportRebuild{Start: b, SourceCheck: true}))
	var err error
	f.scopes, err = DailyReportScopes(ctx, b, b+120*86400, b+120*86400, false)
	require.NoError(t, err)
	require.Equal(t, DailyReportScope{Start: a, Kind: DailyReportUsage}, f.scopes[0])
	ctx, revs, err := f.prepare(t)
	require.NoError(t, err)
	ready, err := DailyReportStagesReady(ctx, f.scopes, revs[b].RequestedAt)
	require.NoError(t, err)
	for i, s := range f.scopes {
		if ready[i] {
			continue
		}
		if s.Kind == DailyReportBilling {
			require.NoError(t, BuildBillingReportDay(ctx, s.Start, "billing-test", "runner", nil, nil))
		} else {
			require.NoError(t, BuildUsageReportDay(ctx, time.Unix(s.Start, 0).In(UsageAnalyticsZone()).Format(time.DateOnly), "billing-test", "runner", nil))
		}
	}
	require.NoError(t, db.Model(&delivery).Update("delivered_at", 0).Error)
	require.ErrorIs(t, PublishScheduledDailyReport(ctx, f.scopes, "billing-test", "runner", b, revs), errDailyReportCoverageDecreased)
	var rows []dailyReportRetry
	require.NoError(t, db.Find(&rows).Error)
	require.Len(t, rows, 1)
	assert.Equal(t, b, rows[0].Start)
	assert.Equal(t, DailyReportBilling, rows[0].Kind)
}

func TestRestorationIncludesIncompleteLinkedBill(t *testing.T) {
	f := setupRestoration(t)
	db := f.db
	a, b := f.start-86400, f.start
	ctx := t.Context()
	require.NoError(t, db.Create(&Log{UserId: 7, Type: LogTypeConsume, CreatedAt: a + 25, Quota: 55, ModelName: "test"}).Error)
	require.NoError(t, BuildUsageReportDay(ctx, time.Unix(a, 0).In(UsageAnalyticsZone()).Format(time.DateOnly), "billing-test", "runner", nil))
	require.NoError(t, BuildBillingReportDay(ctx, a, "billing-test", "runner", nil, nil))
	task := Task{TaskID: "cross-day", UserId: 7, FinishTime: a + 10, Platform: "video", Status: TaskStatusSuccess}
	require.NoError(t, db.Create(&task).Error)
	require.NoError(t, db.Create(&TaskBillingDelivery{TaskRowID: task.ID, Event: "customer_refund", BeforeQuota: 100, AfterQuota: 70, CreatedAt: b + 20, DeliveredAt: time.Now().Unix() + 1}).Error)
	require.NoError(t, mergeReportSource(db, billingReportRebuild{Start: a, SourceCheck: true}))
	var err error
	c := a - 86400
	earlier := Task{TaskID: "earlier-refund", UserId: 7, FinishTime: c + 10, Platform: "video", Status: TaskStatusSuccess}
	require.NoError(t, db.Create(&earlier).Error)
	require.NoError(t, db.Create(&Log{UserId: 7, Type: LogTypeConsume, CreatedAt: c + 5, Quota: 50, ModelName: "test"}).Error)
	require.NoError(t, BuildUsageReportDay(ctx, time.Unix(c, 0).In(UsageAnalyticsZone()).Format(time.DateOnly), "billing-test", "runner", nil))
	require.NoError(t, db.Create(&TaskBillingDelivery{TaskRowID: earlier.ID, Event: "customer_refund", BeforeQuota: 100, AfterQuota: 80, CreatedAt: b + 30, DeliveredAt: b + 31}).Error)
	require.NoError(t, db.Model(&usageReportDay{}).Where("start=?", c).Update("incomplete", true).Error)
	f.start = a
	f.scopes, err = DailyReportScopes(ctx, a, b+120*86400, b+120*86400, false)
	require.NoError(t, err)
	require.Contains(t, f.scopes, DailyReportScope{Start: b, Kind: DailyReportBilling})
	require.Contains(t, f.scopes, DailyReportScope{Start: c, Kind: DailyReportUsage})
	runScheduledReportFixture(t, f.start, f.scopes, nil)
	_, report, err := ResolveBillingReport(ctx, a, b+86399, "")
	require.NoError(t, err)
	report.IncludeIncompleteDates()
	assert.Equal(t, []string{f.date}, report.IncompleteDates)
	assert.Equal(t, 2, report.PublishedDays)
	var linked usageReportDay
	require.NoError(t, db.Where("start=?", c).Take(&linked).Error)
	assert.True(t, linked.Incomplete)
}

func TestRestorationReplacesMissingUsageMarker(t *testing.T) {
	f := setupRestoration(t)
	require.NoError(t, f.db.Where("generation=? AND user_id=-1", f.usage.Generation).Delete(&usageReportDayRow{}).Error)
	runScheduledReportFixture(t, f.start, f.scopes, nil)
	var current usageReportDay
	require.NoError(t, f.db.First(&current).Error)
	assert.NotEqual(t, f.usage.Generation, current.Generation)
	assert.False(t, current.Incomplete)
	var head billingReportHead
	require.NoError(t, f.db.First(&head).Error)
	assert.Equal(t, f.bill.Generation, head.Generation)
	period, err := ResolveUsageAnalyticsPeriod("day", f.date, time.Now().Unix())
	require.NoError(t, err)
	view, _, err := GetPublishedUsageCustomer(WithUsageReportReferences(t.Context(), []UsageReportDayReference{{Start: f.start, Generation: current.Generation}}), period, 7, "")
	require.NoError(t, err)
	assert.EqualValues(t, 40, view.Total.NetQuota)
}

func TestRestorationRechecksManualRefundReference(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	ctx := t.Context()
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

	require.NoError(t, BuildUsageReportDay(ctx, time.Unix(start, 0).In(UsageAnalyticsZone()).Format(time.DateOnly), "billing-test", "runner", nil))
	require.NoError(t, db.Model(&billingReportGeneration{}).Where("start=?", start).Update("incomplete", true).Error)
	f := restorationFixture{db: db, start: start, scopes: []DailyReportScope{{Start: start, Kind: DailyReportBilling}, {Start: start, Kind: DailyReportUsage}}}
	ctx, revs, err := f.prepare(t)
	require.NoError(t, err)
	// The in-day revision and delivery rows do not change.
	duplicate := refund
	duplicate.Id, duplicate.CreatedAt, duplicate.RequestId = 0, start-1, "duplicate"
	require.NoError(t, db.Create(&duplicate).Error)
	require.Error(t, PublishScheduledDailyReport(ctx, f.scopes, "billing-test", "runner", start, revs))
	var g billingReportGeneration
	require.NoError(t, db.First(&g).Error)
	assert.True(t, g.Incomplete)
}
