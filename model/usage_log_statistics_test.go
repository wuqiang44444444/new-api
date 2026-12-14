package model

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
