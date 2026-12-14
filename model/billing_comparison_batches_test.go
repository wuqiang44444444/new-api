package model

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBillingComparisonBatchBoundaries(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	require.NoError(t, db.AutoMigrate(&ArkPrefixCache{}, &ArkPrefixCacheHour{}))
	require.NoError(t, db.Create(&Channel{Id: 21, Name: "fixture"}).Error)
	events := make([]Log, 257)
	for i := range events {
		events[i] = Log{UserId: 7, ChannelId: 21, TokenId: 4, Type: LogTypeConsume, Quota: 100, CreatedAt: start + int64(i), ModelName: "fixture", RequestId: fmt.Sprintf("event-%d", i)}
	}
	require.NoError(t, db.CreateInBatches(&events, 25).Error)
	ctx := WithLowPriorityDailyReport(t.Context())
	// Without a head, the source cursor paces the scan. Pressure can
	// still interrupt it between pages, and no partial digest may escape.
	readSource := 0
	yield := WithDailyReportBatchExecutor(ctx, func(batch context.Context, _ bool, run func(context.Context) error) error {
		if pages, active := BillingComparisonRead(batch); active && pages == 0 {
			readSource++
			if readSource > 1 {
				return ErrDailyReportResourcePressure
			}
		}
		return run(batch)
	})
	stopped, err := CompareBillingReportDay(yield, start, nil)
	require.ErrorIs(t, err, ErrDailyReportResourcePressure)
	require.Nil(t, stopped)
	assert.False(t, BillingComparisonSnapshotActive())
	var missing BillingComparisonMetrics
	unpublished, err := CompareBillingReportDay(WithBillingComparisonMetrics(ctx, &missing), start, nil)
	require.NoError(t, err)
	assert.Zero(t, missing.DetailBatches)
	require.EqualValues(t, 257, unpublished.ByUser[7].MissingProjection)
	require.NoError(t, BuildBillingReportDay(t.Context(), start, "billing-test", "runner", nil, nil))
	// An interrupted comparison must not return a partial digest. Retry
	// below from a new snapshot, including the full page and its tail.
	var interrupted BillingComparisonMetrics
	limited := WithDailyReportBatchExecutor(WithBillingComparisonMetrics(ctx, &interrupted), func(batch context.Context, park bool, run func(context.Context) error) error {
		if interrupted.DetailBatches != 0 {
			return context.DeadlineExceeded
		}
		return run(batch)
	})
	partial, err := CompareBillingReportDay(limited, start, nil)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Nil(t, partial)
	require.Positive(t, interrupted.DetailRows)
	assert.Less(t, interrupted.DetailRows, int64(len(events)))
	assert.False(t, BillingComparisonSnapshotActive())
	var generation string
	for _, tc := range []struct{ limit, batches int }{{25, 11}, {64, 5}, {128, 3}, {256, 2}} {
		var stats BillingComparisonMetrics
		run := context.WithValue(ctx, comparisonLimitKey{}, tc.limit)
		result, err := CompareBillingReportDay(WithBillingComparisonMetrics(run, &stats), start, nil)
		require.NoError(t, err)
		require.EqualValues(t, tc.batches, stats.DetailBatches)
		assert.EqualValues(t, 257, stats.DetailRows)
		assert.Equal(t, unpublished.Digest, result.Digest)
		assert.Equal(t, unpublished.ByUser[7].Digest, result.ByUser[7].Digest)
		assert.False(t, result.ByUser[7].disputed())
		assert.EqualValues(t, 25700, result.ByUser[7].Gross)
		generation = result.Previous
	}
	// Equal charges on a source-page boundary and the short final batch
	// must be attributed to both sides of the ownership conflict.
	require.NoError(t, db.Model(&billingReportLine{}).Where("generation=? AND source_id IN ?", generation, []int{events[128].Id, events[256].Id}).Update("user_id", 8).Error)
	for _, limit := range []int{25, 64, 128, 256} {
		result, err := CompareBillingReportDay(context.WithValue(ctx, comparisonLimitKey{}, limit), start, nil)
		require.NoError(t, err)
		assert.True(t, result.ConflictingOwners)
		require.NotNil(t, result.ByUser[8])
		assert.EqualValues(t, 2, result.ByUser[7].Changed)
		assert.EqualValues(t, 2, result.ByUser[8].Changed)
		assert.EqualValues(t, 25700, result.ByUser[7].Gross)
	}
}

func TestBillingComparisonOversizedRowRetainsNeighbors(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	require.NoError(t, db.AutoMigrate(&ArkPrefixCache{}, &ArkPrefixCacheHour{}))
	require.NoError(t, db.Create(&Channel{Id: 21, Name: "fixture"}).Error)
	for i, name := range []string{"left", "wide", "right"} {
		require.NoError(t, db.Create(&Log{UserId: 7, ChannelId: 21, TokenId: 4, Type: LogTypeConsume, Quota: 11, CreatedAt: start + int64(i), ModelName: "fixture", TokenName: name}).Error)
	}
	explain := func(log *Log, row *CustomerExportRow) {
		if log.TokenName == "wide" {
			row.EstimateReasons = []string{strings.Repeat("x", 1<<20)}
		}
	}
	require.NoError(t, BuildBillingReportDay(t.Context(), start, "billing-test", "runner", nil, explain))
	var metrics BillingComparisonMetrics
	result, err := CompareBillingReportDay(WithBillingComparisonMetrics(WithLowPriorityDailyReport(t.Context()), &metrics), start, explain)
	require.NoError(t, err)
	assert.EqualValues(t, 3, metrics.DetailBatches)
	assert.EqualValues(t, 3, metrics.DetailRows)
	assert.EqualValues(t, 33, result.ByUser[7].Gross)
	assert.False(t, result.ByUser[7].disputed())
	// With narrow candidates only the stored middle event is wide.
	narrow, err := CompareBillingReportDay(WithLowPriorityDailyReport(t.Context()), start, nil)
	require.NoError(t, err)
	assert.EqualValues(t, 1, narrow.ByUser[7].Changed)
	assert.EqualValues(t, 33, narrow.ByUser[7].Gross)
}

// A published count is a consistency check, never a limit on the old rows
// examined. Include sparse IDs and owners on both sides of a page boundary.
func TestBillingComparisonCountsMissingSourcesBeyondRecordedTotal(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	require.NoError(t, db.AutoMigrate(&ArkPrefixCache{}, &ArkPrefixCacheHour{}))
	generation := billingReportGeneration{ID: "incomplete-history", Start: start, Published: true, Rows: 0}
	require.NoError(t, db.Create(&generation).Error)
	require.NoError(t, db.Create(&billingReportHead{Start: start, Generation: generation.ID}).Error)
	lines := make([]billingReportLine, 2051)
	for i := range lines {
		lines[i] = billingReportLine{Generation: generation.ID, MonthStart: generation.MonthStart, SourceID: int64(i*3 + 1), UserID: 7 + i%2}
	}
	require.NoError(t, db.CreateInBatches(lines, 50).Error)
	result, err := CompareBillingReportDay(WithLowPriorityDailyReport(t.Context()), start, nil)
	require.NoError(t, err)
	assert.True(t, result.Incomplete)
	require.Contains(t, result.ByUser, 7)
	require.Contains(t, result.ByUser, 8)
	assert.EqualValues(t, 1026, result.ByUser[7].MissingSource)
	assert.EqualValues(t, 1025, result.ByUser[8].MissingSource)
	assert.Zero(t, result.Rows)
}
