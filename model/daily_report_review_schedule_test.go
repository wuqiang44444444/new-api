package model

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestDailyReportReviewConflictDefersRejectedDay(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	require.NoError(t, db.AutoMigrate(&ArkPrefixCache{}, &ArkPrefixCacheHour{}, &BillingStatementRetention{}, &CustomerExportJob{}))
	require.NoError(t, db.Create(&Channel{Id: 21, Name: "fixture"}).Error)
	ctx := t.Context()
	require.NoError(t, db.Create(&Log{UserId: 7, ChannelId: 21, TokenId: 7, Type: LogTypeConsume, Quota: 100, CreatedAt: start, ModelName: "fixture"}).Error)
	require.NoError(t, BuildBillingReportDay(ctx, start, "billing-test", "runner", nil, nil))
	date := time.Unix(start, 0).In(UsageAnalyticsZone()).Format(time.DateOnly)
	require.NoError(t, BuildUsageReportDay(ctx, date, "billing-test", "runner", nil))
	report, err := CompareBillingReportDay(ctx, start, nil)
	require.NoError(t, err)
	receipt := billingReportObservation{EvidenceHash: strings.Repeat("a", 64), Start: start, Attempt: 2, Phase: "review", Previous: report.Previous, SnapshotAt: report.SnapshotAt}
	guards, err := prepareBillingReviewGuards(ctx, db, receipt, report)
	require.NoError(t, err)
	require.Len(t, guards.additions, 1)
	require.NoError(t, preserveBillingReviewGuards(db, guards))
	today := start + 4*86400
	require.NoError(t, DiscoverLateBillingReportDays(ctx, today))
	require.NoError(t, db.Create(&Log{UserId: 7, ChannelId: 21, TokenId: 7, Type: LogTypeConsume, Quota: 20, CreatedAt: start + 1, ModelName: "fixture"}).Error)
	require.NoError(t, DiscoverLateBillingReportDays(ctx, today))
	day, rev, due, only, err := NextDailyReportDay(ctx, today, today)
	require.NoError(t, err)
	require.True(t, due)
	require.Equal(t, start, day)
	scopes, err := DailyReportScopes(ctx, start, today, today, only)
	require.NoError(t, err)
	revisions, err := DailyReportRebuildRevisions(ctx, scopes)
	require.NoError(t, err)
	build, err := WithDailyReportLogBoundary(WithScheduledReportRechecks(WithDailyReportRebuildRevisions(StageDailyReport(ctx), revisions)))
	require.NoError(t, err)
	require.ErrorIs(t, BuildBillingReportDay(build, start, "billing-test", "runner", nil, nil), errBillingReviewConflict)
	var written int64
	require.NoError(t, db.Model(&billingReportLine{}).Count(&written).Error)
	assert.EqualValues(t, 1, written)
	require.NoError(t, db.Model(&billingReportGeneration{}).Count(&written).Error)
	assert.EqualValues(t, 1, written)
	var head billingReportHead
	require.NoError(t, db.Where("start=?", start).Take(&head).Error)
	assert.Equal(t, report.Previous, head.Generation)
	var retry dailyReportRetry
	require.NoError(t, db.Where("start=? AND kind=?", start, DailyReportBilling).Take(&retry).Error)
	assert.True(t, retry.CoverageIssue)
	assert.Equal(t, "review_conflict", retry.FailureReason)
	assert.Greater(t, retry.RetryAt, time.Now().Unix())
	day, _, due, _, err = NextDailyReportDay(t.Context(), today, today)
	require.NoError(t, err)
	assert.True(t, due)
	assert.NotEqual(t, start, day)
	var stages int64
	require.NoError(t, db.Model(&dailyReportStage{}).Where("start=?", start).Count(&stages).Error)
	assert.Zero(t, stages)
	require.NoError(t, RequestBillingReportRebuild(ctx, date))
	// A delayed retry write from the old attempt must not block this refresh.
	require.NoError(t, DeferDailyReportDate(build, start, DailyReportBilling, errBillingReviewConflict))
	var warning dailyReportRetry
	require.NoError(t, db.Where("start=? AND kind=?", start, DailyReportBilling).Take(&warning).Error)
	assert.True(t, warning.CoverageIssue)
	assert.Zero(t, warning.RetryAt)
	day, next, due, _, err := NextDailyReportDay(ctx, today, today)
	require.NoError(t, err)
	assert.True(t, due)
	assert.Equal(t, start, day)
	assert.Greater(t, next, rev)
	// Rebuild against the new revision. A failed diagnostic write must not
	// hide the conflict or advance the protected head.
	revisions, err = DailyReportRebuildRevisions(ctx, scopes)
	require.NoError(t, err)
	build, err = WithDailyReportLogBoundary(WithScheduledReportRechecks(WithDailyReportRebuildRevisions(StageDailyReport(ctx), revisions)))
	require.NoError(t, err)
	require.NoError(t, BuildBillingReportDay(build, start, "billing-test", "runner", nil, nil))
	require.NoError(t, BuildUsageReportDay(build, date, "billing-test", "runner", nil))
	var completed []string
	require.NoError(t, db.Model(&dailyReportStage{}).Where("start=?", start).Order("kind").Pluck("generation", &completed).Error)
	require.NotEmpty(t, completed)
	fault := errors.New("retry unavailable")
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test_retry_failure", func(tx *gorm.DB) {
		if tx.Statement.Table == "daily_report_retries" {
			tx.AddError(fault)
		}
	}))
	err = PublishScheduledDailyReport(build, scopes, "billing-test", "runner", start, revisions)
	require.ErrorIs(t, err, errBillingReviewConflict)
	require.ErrorIs(t, err, fault)
	var retained []string
	require.NoError(t, db.Model(&dailyReportStage{}).Where("start=?", start).Order("kind").Pluck("generation", &retained).Error)
	assert.Equal(t, completed, retained)
	require.NoError(t, db.Callback().Create().Remove("test_retry_failure"))
	require.ErrorIs(t, PublishScheduledDailyReport(build, scopes, "billing-test", "runner", start, revisions), errBillingReviewConflict)
	require.NoError(t, db.Model(&dailyReportStage{}).Where("start=?", start).Count(&stages).Error)
	assert.Zero(t, stages)
	var after billingReportHead
	require.NoError(t, db.Where("start=?", start).Take(&after).Error)
	assert.Equal(t, head, after)
}

func TestDailyReportRefundRecoveryAndHintScope(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	ctx := t.Context()
	today := start + 14*86400
	now := today + 5*3600
	checked := now - 3*86400
	refund := start + 2*86400
	for d := today - 86400; d >= today-dailyReportLookbackSeconds; d -= 86400 {
		gen := time.Unix(d, 0).In(UsageAnalyticsZone()).Format(time.DateOnly)
		at := now
		if d == start || d == refund {
			at = checked
		}
		require.NoError(t, db.Create(&billingReportHead{Start: d, Generation: gen, AsOf: at}).Error)
		require.NoError(t, db.Create(&usageReportDay{Start: d, Generation: gen, AsOf: at, MeterVersion: usageReportMeterVersion}).Error)
	}
	task := Task{TaskID: "review-cross", UserId: 7, Status: TaskStatusSuccess, FinishTime: start + 1}
	require.NoError(t, db.Create(&task).Error)
	require.NoError(t, db.Model(&task).Updates(map[string]any{"video_refund_state": "pending", "video_refund_requested_at": now - overdueBillingRefundSeconds - 1}).Error)
	day, _, due, only, err := NextDailyReportDay(ctx, today, now)
	require.NoError(t, err)
	require.True(t, due && only)
	require.Equal(t, start, day)
	scopes, err := DailyReportScopes(ctx, day, today, now, only)
	require.NoError(t, err)
	assert.Equal(t, []DailyReportScope{{Start: start, Kind: DailyReportUsage}}, scopes)
	// The hint remains pending while another task has already refunded.
	refunded := Task{TaskID: "refunded", UserId: 7, Status: TaskStatusSuccess, FinishTime: start + 2}
	require.NoError(t, db.Create(&refunded).Error)
	require.NoError(t, db.Model(&refunded).Updates(map[string]any{"video_refund_state": "refunded", "video_refund_completed_at": checked}).Error)
	day, _, due, only, err = NextDailyReportDay(ctx, today, now)
	require.NoError(t, err)
	assert.True(t, due && !only)
	assert.Equal(t, start, day)
	require.NoError(t, db.Create(&TaskBillingDelivery{TaskRowID: refunded.ID, Event: "customer_refund", BeforeQuota: 100, AfterQuota: 0, CreatedAt: refund + 1, DeliveredAt: checked}).Error)
	day, _, due, only, err = NextDailyReportDay(ctx, today, now)
	require.NoError(t, err)
	require.True(t, due && !only)
	require.Equal(t, refund, day)
	scopes, err = DailyReportScopes(ctx, day, today, now, only)
	require.NoError(t, err)
	assert.Contains(t, scopes, DailyReportScope{Start: start, Kind: DailyReportUsage})
	assert.Contains(t, scopes, DailyReportScope{Start: refund, Kind: DailyReportBilling})
	// A delivery arriving after hint selection can expand even the same day.
	require.NoError(t, db.Model(&TaskBillingDelivery{}).Where("task_row_id=?", refunded.ID).Update("created_at", start+3).Error)
	scopes, err = DailyReportScopes(ctx, start, today, now, true)
	require.NoError(t, err)
	assert.Contains(t, scopes, DailyReportScope{Start: start, Kind: DailyReportBilling})
	// A prior billing day under review cannot be skipped for a later completion.
	require.NoError(t, db.Model(&refunded).Update("finish_time", refund+1).Error)
	require.NoError(t, DeferDailyReportDate(ctx, start, DailyReportBilling, errBillingReviewConflict))
	_, err = DailyReportScopes(ctx, refund, today, now, false)
	require.ErrorIs(t, err, ErrDailyReportDeferred)
	require.NoError(t, db.Where("start=?", start).Delete(&dailyReportRetry{}).Error)
	require.NoError(t, db.Model(&refunded).Update("finish_time", start+2).Error)
	require.NoError(t, db.Model(&TaskBillingDelivery{}).Where("task_row_id=?", refunded.ID).Update("created_at", refund+1).Error)
	require.NoError(t, db.Model(&billingReportHead{}).Where("start=?", refund).Update("checked_at", now).Error)
	require.NoError(t, db.Model(&usageReportDay{}).Where("start=?", start).Update("checked_at", now).Error)
	_, _, due, _, err = NextDailyReportDay(ctx, today, now)
	require.NoError(t, err)
	assert.False(t, due)
}

func TestDailyReportArchivedLateWriteRequiresReview(t *testing.T) {
	db, month, _ := setupBillingReportTest(t)
	if db.Dialector.Name() != "postgres" {
		t.Skip("PostgreSQL month routes")
	}
	ctx := t.Context()
	start := time.Unix(month, 0).In(UsageAnalyticsZone()).AddDate(0, -4, 0).Unix()
	require.NoError(t, db.AutoMigrate(&monthArchiveRoute{}))
	require.NoError(t, db.Create(&monthArchiveRoute{ArchiveReceipt: ArchiveReceipt{Month: start, Dataset: "logs"}, State: "detached"}).Error)
	require.NoError(t, DiscoverLateBillingReportDays(ctx, month))
	require.NoError(t, db.Create(&Log{UserId: 7, CreatedAt: start + 1, Type: LogTypeConsume, Quota: 1}).Error)
	require.NoError(t, DiscoverLateBillingReportDays(ctx, month))
	var retry dailyReportRetry
	require.NoError(t, db.Where("start=? AND kind=?", start, DailyReportBilling).Take(&retry).Error)
	assert.Equal(t, "archive_review", retry.FailureReason)
	assert.True(t, retry.CoverageIssue)
	var n int64
	require.NoError(t, db.Model(&billingReportRebuild{}).Where("start=?", start).Count(&n).Error)
	assert.Zero(t, n)
	_, err := DailyReportScopes(ctx, start, month, retry.RetryAt, false)
	require.ErrorIs(t, err, errArchiveIntegrity)
}
