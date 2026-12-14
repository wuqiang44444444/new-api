package model

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScheduledProjectionReuse(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	require.NoError(t, db.Create(&Channel{Id: 21, Name: "stable"}).Error)
	require.NoError(t, db.Create(&Log{UserId: 7, TokenId: 5, ChannelId: 21, ModelName: "example", Type: LogTypeConsume, CreatedAt: start + 10, Quota: 40}).Error)
	date := time.Unix(start, 0).In(UsageAnalyticsZone()).Format(time.DateOnly)
	scopes := []DailyReportScope{{Start: start, Kind: DailyReportBilling}, {Start: start, Kind: DailyReportUsage}}
	run := func(runner string) error {
		revisions, err := DailyReportRebuildRevisions(t.Context(), scopes)
		if err != nil {
			return err
		}
		ctx, err := WithDailyReportLogBoundary(WithScheduledReportRechecks(StageDailyReport(t.Context())))
		if err != nil {
			return err
		}
		ctx = WithDailyReportRebuildRevisions(ctx, revisions)
		if err := BuildUsageReportDay(ctx, date, "billing-test", "runner", nil); err != nil {
			return err
		}
		if err := BuildBillingReportDay(ctx, start, "billing-test", "runner", nil, nil); err != nil {
			return err
		}
		return PublishScheduledDailyReport(ctx, scopes, "billing-test", runner, start, revisions)
	}
	require.NoError(t, run("runner"))
	var first billingReportHead
	var usage usageReportDay
	require.NoError(t, db.First(&first).Error)
	require.NoError(t, db.First(&usage).Error)
	paused := WithDailyReportValidationGate(WithScheduledReportRechecks(StageDailyReport(t.Context())), func(ctx context.Context) error {
		if ctx.Value(billingComparisonSnapshotKey{}) != nil {
			return ErrDailyReportResourcePressure
		}
		return nil
	})
	require.ErrorIs(t, BuildBillingReportDay(paused, start, "billing-test", "runner", func(ctx context.Context) error {
		require.Nil(t, ctx.Value(billingComparisonSnapshotKey{}), "snapshot must never park")
		return nil
	}, nil), ErrDailyReportResourcePressure)
	require.ErrorIs(t, run("expired"), ErrSystemTaskLockLost)
	var before billingReportHead
	require.NoError(t, db.First(&before).Error)
	require.Equal(t, first, before)
	require.NoError(t, run("runner"))
	var after billingReportHead
	var second usageReportDay
	require.NoError(t, db.First(&after).Error)
	require.NoError(t, db.First(&second).Error)
	assert.Equal(t, first.Generation, after.Generation)
	assert.Equal(t, usage.Generation, second.Generation)
	assert.NotZero(t, second.CheckedAt)
	assert.NotZero(t, after.CheckedAt)
	var count int64
	for _, table := range []any{&billingReportGeneration{}, &billingReportLine{}} {
		require.NoError(t, db.Model(table).Count(&count).Error)
		assert.EqualValues(t, 1, count)
	}
	// A late event may already be included when the scheduled comparison runs.
	require.NoError(t, queueFullDailyReportRebuilds(db, []int64{start}, time.Now().UnixNano(), false))
	require.NoError(t, run("runner"))
	require.NoError(t, db.Model(&billingReportRebuild{}).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, db.Model(&billingReportGeneration{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	require.NoError(t, queueFullDailyReportRebuilds(db, []int64{start}, time.Now().UnixNano(), false))
	require.NoError(t, db.Model(&Log{}).Where("user_id=?", 7).UpdateColumn("token_name", "renamed").Error)
	require.NoError(t, run("runner"))
	var changed billingReportHead
	require.NoError(t, db.First(&changed).Error)
	assert.NotEqual(t, first.Generation, changed.Generation)
	assert.Zero(t, changed.CheckedAt)
	var line billingReportLine
	require.NoError(t, db.Where("generation=?", changed.Generation).Take(&line).Error)
	assert.Equal(t, "renamed", line.TokenName)
	var unchangedUsage usageReportDay
	require.NoError(t, db.First(&unchangedUsage).Error)
	assert.Equal(t, usage.Generation, unchangedUsage.Generation)
	require.NoError(t, db.Model(&Log{}).Where("user_id=?", 7).UpdateColumn("quota", 50).Error)
	require.ErrorIs(t, run("runner"), errDailyReportCoverageDecreased)
	var protected billingReportHead
	require.NoError(t, db.First(&protected).Error)
	assert.Equal(t, changed, protected)
}

func TestScheduledRecheckCrossDayScope(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	refund := start + 86400
	today := start + 4*86400
	task := Task{TaskID: "refund-scope", UserId: 7, Status: TaskStatusSuccess, FinishTime: start + 10}
	require.NoError(t, db.Create(&task).Error)
	delivery := TaskBillingDelivery{TaskRowID: task.ID, Event: "customer_refund", BeforeQuota: 100, AfterQuota: 80, CreatedAt: refund + 10, DeliveredAt: refund + 20}
	require.NoError(t, db.Create(&delivery).Error)
	require.NoError(t, db.Create(&billingReportHead{Start: refund, AsOf: refund + 12, CheckedAt: refund + 30, Generation: "billing"}).Error)
	require.NoError(t, db.Create(&usageReportDay{Start: start, AsOf: refund + 13, CheckedAt: refund + 25, Generation: "usage"}).Error)
	scopes, err := DailyReportScopes(t.Context(), start, today, today, false)
	require.NoError(t, err)
	linked := DailyReportScope{Start: refund, Kind: DailyReportBilling}
	assert.NotContains(t, scopes, linked)
	require.NoError(t, db.Model(&delivery).Update("delivered_at", refund+26).Error)
	scopes, err = DailyReportScopes(t.Context(), start, today, today, false)
	require.NoError(t, err)
	assert.Contains(t, scopes, linked)
}
