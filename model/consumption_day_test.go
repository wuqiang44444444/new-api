package model

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func consumptionDayFixture(t *testing.T, mode string) (context.Context, *gorm.DB, consumptionWorker, consumptionTestDay) {
	t.Helper()
	ctx, db, w, day := consumptionTestWorker(t, mode)
	require.NoError(t, db.Migrator().CreateTable(&Log{}, &Task{}, &TaskBillingDelivery{}, &TaskCreateAttempt{}, &BatchJob{}, &BatchJobLine{}, &ArkPrefixCache{}, &ArkPrefixCacheHour{}, &BillingStatementRetention{}))
	return ctx, db, w, consumptionTestDay{day}
}

type consumptionTestDay struct{ day int64 }

func publishConsumptionDay(t *testing.T, ctx context.Context, w consumptionWorker, s consumptionTestDay, rows ...consumptionFact) {
	t.Helper()

	require.NoError(t, w.build(ctx, s.day, s.day+100000, consumptionInputPage(rows...)))
}

func testQuota(value int64) *int64 {
	return &value
}

func consumptionTestLog(t *testing.T, day int64, id int, amount int) (Log, consumptionFact) {
	t.Helper()
	l := Log{Id: id, Type: LogTypeConsume, UserId: 7, TokenId: 5, ChannelId: 2, RequestId: fmt.Sprintf("fixture-%d", id), CreatedAt: day + 300, Quota: amount, ModelName: "model", PromptTokens: 8, CompletionTokens: 2, Other: `{"billing_mode":"token","usage_semantic":"openai","admin_info":{"usage_billing_path":"upstream"}}`}
	f, err := (consumptionLogRow{Log: l}).fact(3, nil)
	require.NoError(t, err)
	require.NotNil(t, f)
	return l, *f
}
