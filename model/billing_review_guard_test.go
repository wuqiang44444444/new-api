package model

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBillingReviewPreservesOtherCustomer(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	require.NoError(t, db.AutoMigrate(&ArkPrefixCache{}, &ArkPrefixCacheHour{}, &BillingStatementRetention{}, &CustomerExportJob{}))
	require.NoError(t, db.Create(&Channel{Id: 21, Name: "fixture"}).Error)
	ctx := t.Context()
	for _, id := range []int{7, 8} {
		require.NoError(t, db.Create(&Log{UserId: id, ChannelId: 21, TokenId: id, Type: LogTypeConsume, Quota: 100, CreatedAt: start, ModelName: "fixture"}).Error)
	}
	require.NoError(t, db.Create(&Log{UserId: 7, ChannelId: 21, TokenId: 97, Type: LogTypeConsume, Quota: 13, CreatedAt: start + 3, ModelName: "other"}).Error)
	require.NoError(t, BuildBillingReportDay(ctx, start, "billing-test", "runner", nil, nil))
	report, err := CompareBillingReportDay(ctx, start, nil)
	require.NoError(t, err)
	require.Contains(t, report.ByUser, 7)
	require.Contains(t, report.ByUser, 8)
	report.ByUser[8].DeliveryGaps = 1
	receipt := billingReportObservation{EvidenceHash: strings.Repeat("a", 64), Start: start, Attempt: 2, Phase: "review", Previous: report.Previous, SnapshotAt: time.Unix(start+2*billingReportDaySeconds+dailyReportCloseDelay, 0).UnixNano() - 1}
	guards, err := prepareBillingReviewGuards(ctx, db, receipt, report)
	require.NoError(t, err)
	assert.Empty(t, guards)
	receipt.SnapshotAt = report.SnapshotAt
	// Pressure can arrive after comparison but before the independent
	// protection read. Never publish a partial guard; allow a clean retry.
	paused := WithDailyReportBatchExecutor(WithLowPriorityDailyReport(ctx), func(batch context.Context, _ bool, read func(context.Context) error) error {
		if _, active := BillingComparisonRead(batch); active {
			return ErrDailyReportResourcePressure
		}
		return read(batch)
	})
	guards, err = prepareBillingReviewGuards(paused, db, receipt, report)
	require.ErrorIs(t, err, ErrDailyReportResourcePressure)
	require.Nil(t, guards)
	var pinned int64
	require.NoError(t, db.Model(&billingReviewGuard{}).Count(&pinned).Error)
	require.Zero(t, pinned)
	guards, err = prepareBillingReviewGuards(ctx, db, receipt, report)
	require.NoError(t, err)
	require.Len(t, guards.additions, 1)
	require.Equal(t, 7, guards.additions[0].UserID)
	require.NoError(t, preserveBillingReviewGuards(db, guards))
	var metrics BillingComparisonMetrics
	retry, err := prepareBillingReviewGuards(WithBillingComparisonMetrics(ctx, &metrics), db, receipt, report)
	require.NoError(t, err)
	require.Empty(t, retry.additions)
	assert.EqualValues(t, 1, metrics.ReusedGuards)
	assert.Zero(t, metrics.GuardBatches)
	require.NoError(t, preserveBillingReviewGuards(db, retry))
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, tx.Model(&billingReviewGuard{}).Where("start = ?", start).Update("content", strings.Repeat("z", 64)).Error)
	_, err = prepareBillingReviewGuards(ctx, tx, receipt, report)
	require.ErrorIs(t, err, ErrBillingStatementSourceIncomplete)
	require.NoError(t, tx.Where("start = ?", start).Delete(&billingReviewGuard{}).Error)
	require.ErrorIs(t, preserveBillingReviewGuards(tx, retry), errDailyReportSourceChanged)
	require.NoError(t, tx.Rollback().Error)
	require.NoError(t, db.Create(&Log{UserId: 8, ChannelId: 21, TokenId: 8, Type: LogTypeConsume, Quota: 20, CreatedAt: start + 1, ModelName: "fixture"}).Error)
	require.NoError(t, BuildBillingReportDay(ctx, start, "billing-test", "runner", nil, nil))
	var current billingReportHead
	require.NoError(t, db.Where("start = ?", start).Take(&current).Error)
	require.NotEqual(t, report.Previous, current.Generation)
	var moved billingReviewGuard
	require.NoError(t, db.First(&moved).Error)
	assert.Equal(t, report.Previous, moved.OriginalGeneration)
	assert.Equal(t, current.Generation, moved.ReviewedGeneration)
	assert.Equal(t, guards.additions[0].Content, moved.Content)
	assert.Equal(t, receipt.EvidenceHash, moved.EvidenceHash)
	now := time.Now().Unix() + 3600
	job := CustomerExportJob{JobID: "keep-original", Status: CustomerExportJobStatusRunning}
	require.NoError(t, db.Create(&job).Error)
	require.NoError(t, db.Create(&dailyReportExportReference{Generation: report.Previous, JobID: job.JobID}).Error)
	pruned, err := PruneBillingReportGenerations(ctx, now)
	require.NoError(t, err)
	assert.False(t, pruned)
	require.NoError(t, db.Model(&job).Update("status", CustomerExportJobStatusSucceeded).Error)
	pruned, err = PruneBillingReportGenerations(ctx, now)
	require.NoError(t, err)
	require.True(t, pruned)
	pruned, err = PruneBillingReportGenerations(ctx, now+60)
	require.NoError(t, err)
	assert.False(t, pruned)
	var deleted int64
	budget := WithBillingReportCleanupBudget(ctx, 2, func(b BillingReportCleanupBatch) { deleted += b.Rows })
	for _, want := range []int64{2, 3} {
		pruned, err = PruneBillingReportGenerations(budget, now+61)
		require.NoError(t, err)
		assert.True(t, pruned)
		assert.Equal(t, want, deleted)
	}
	require.NoError(t, db.Model(&Log{}).Where("user_id = ?", 7).UpdateColumn("token_id", 77).Error)
	require.ErrorIs(t, BuildBillingReportDay(ctx, start, "billing-test", "runner", nil, nil), errDailyReportCoverageDecreased)
	var after billingReportHead
	require.NoError(t, db.Where("start = ?", start).Take(&after).Error)
	assert.Equal(t, current, after)
	var kept billingReportLine
	require.NoError(t, db.Where("generation = ? AND user_id = ?", current.Generation, 7).Order("source_id").Take(&kept).Error)
	assert.Equal(t, 7, kept.TokenID)
	var previous int64
	require.NoError(t, db.Model(&billingReportLine{}).Where("generation = ?", report.Previous).Count(&previous).Error)
	assert.Zero(t, previous)
}
