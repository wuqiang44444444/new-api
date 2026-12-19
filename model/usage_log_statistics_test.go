package model

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestUsageLogRateUsesOpenStartAndClosedEnd(t *testing.T) {
	db := setupBillingReconciliationTestDB(t)
	const now int64 = 1800000000
	require.NoError(t, db.Create(&[]Log{
		{UserId: 1, CreatedAt: now - 60, Type: LogTypeConsume, PromptTokens: 100},
		{UserId: 1, CreatedAt: now - 59, Type: LogTypeConsume, PromptTokens: 2, CompletionTokens: 3},
		{UserId: 1, CreatedAt: now, Type: LogTypeConsume, PromptTokens: 4, CompletionTokens: 6},
		{UserId: 1, CreatedAt: now + 1, Type: LogTypeConsume, PromptTokens: 200},
		{UserId: 1, CreatedAt: now, Type: LogTypeRefund, PromptTokens: 300},
		{UserId: 2, CreatedAt: now, Type: LogTypeConsume, PromptTokens: 400},
	}).Error)
	for _, tc := range []struct {
		name     string
		filter   LogFilter
		rpm, tpm int64
	}{
		{"ignores the displayed dates", LogFilter{StartTimestamp: 10, EndTimestamp: 20}, 2, 15},
		{"consume only", LogFilter{Type: LogTypeConsume}, 2, 15},
		{"non consumption", LogFilter{Type: LogTypeRefund}, 0, 0},
		{"no match", LogFilter{TokenID: 19}, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := usageLogRateAt(t.Context(), 1, tc.filter, now)
			require.NoError(t, err)
			assert.Equal(t, UsageLogRate{Start: now - 60, End: now, Rpm: tc.rpm, Tpm: tc.tpm}, result)
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := usageLogRateAt(ctx, 1, LogFilter{}, now)
	require.ErrorIs(t, err, context.Canceled)
	_, err = GetUsageLogSummary(ctx, 1, LogFilter{StartTimestamp: now - 60, EndTimestamp: now}, 0)
	require.ErrorIs(t, err, context.Canceled)
}

func TestUsageLogSummaryWhenForegroundPoolIsBusy(t *testing.T) {
	db := setupBillingReconciliationTestDB(t)
	require.NoError(t, db.Create(&[]Log{
		{UserId: 7, CreatedAt: 100, Type: LogTypeConsume, Quota: 27},
		{UserId: 7, CreatedAt: 200, Type: LogTypeRefund, Quota: 13},
		{UserId: 8, CreatedAt: 150, Type: LogTypeConsume, Quota: 10},
		{UserId: 7, CreatedAt: 201, Type: LogTypeConsume, Quota: 5},
	}).Error)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	busy, err := pool.Conn(t.Context())
	require.NoError(t, err)
	defer busy.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	filter := LogFilter{StartTimestamp: 100, EndTimestamp: 200}
	summary, err := GetUsageLogSummary(ctx, 7, filter, 0)
	require.NoError(t, err)
	assert.Equal(t, UsageLogSummary{Total: 2, Quota: 27}, summary)
	filter.RequestId = "absent"
	empty, err := GetUsageLogSummary(ctx, 0, filter, 0)
	require.NoError(t, err)
	assert.Equal(t, UsageLogSummary{}, empty)
}

func TestUsageLogSummaryQueueCancellation(t *testing.T) {
	db := setupBillingReconciliationTestDB(t)
	require.NoError(t, db.Create(&Log{UserId: 1, CreatedAt: 150, Type: LogTypeConsume, Quota: 15}).Error)
	filter := LogFilter{StartTimestamp: 100, EndTimestamp: 200}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var reads int
	require.NoError(t, db.Callback().Row().Before("gorm:row").Register("cancel_queued_summary", func(q *gorm.DB) {
		reads++
		if reads == 1 {
			// Hold the only summary slot while a canceled caller tries to enter.
			cancel()
			_, err := GetUsageLogSummary(ctx, 1, filter, 0)
			require.ErrorIs(t, err, context.Canceled)
			assert.Equal(t, 1, reads, "a canceled waiter must not start a scan")
		}
	}))
	for range 2 {
		summary, err := GetUsageLogSummary(t.Context(), 1, filter, 0)
		require.NoError(t, err)
		assert.Equal(t, UsageLogSummary{Total: 1, Quota: 15}, summary)
	}
}
