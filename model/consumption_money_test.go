package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConsumptionQuotaMissingAndZero(t *testing.T) {
	ctx, db, _, s := consumptionDayFixture(t, "parallel")
	for i, quota := range []any{nil, 0, 7} {
		log, _ := consumptionTestLog(t, s.day, i+1, 7)
		log.Other = `{"billing_mode":"token","usage_semantic":"openai","admin_info":{"statement_original_quota":0}}`
		require.NoError(t, db.Create(&log).Error)
		require.NoError(t, db.Model(&Log{}).Where("id=?", log.Id).UpdateColumn("quota", quota).Error)
	}
	rows, err := readConsumptionLogPage(ctx, db, s.day, s.day+86400, logPageCursor{}, 10)
	require.NoError(t, err)
	require.Len(t, rows, 3)
	for i, want := range []*int64{testQuota(7), testQuota(0), nil} {
		f, err := rows[i].fact(5, nil)
		require.NoError(t, err)
		require.NotNil(t, f)
		assert.Equal(t, want, f.Line.FinalQuota)
		assert.Equal(t, testQuota(0), f.Line.OriginalQuota)
	}
}

func TestConsumptionNativeTaskQuotaRequiresFinalSettlement(t *testing.T) {
	for _, tc := range []struct {
		name, privateData string
		final, original   *int64
	}{
		{"precharge", `{"billing_context":{"initial_calculation":{"quota":0,"original_quota":15}}}`, nil, nil},
		{"zero delta explicitly settled", `{"billing_context":{"settlement_calculation_version":1,"settlement_calculation":{"quota":0,"original_quota":15}}}`, testQuota(0), testQuota(15)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := (consumptionTaskRow{ID: 1, FinishTime: 1795968001, UserId: 7, AppID: 3, Status: TaskStatusSuccess, PrivateData: []byte(tc.privateData)}).task()
			f, err := consumptionFromTask(&task, nil)
			require.NoError(t, err)
			require.NotNil(t, f)
			assert.Equal(t, tc.final, f.Line.FinalQuota)
			assert.Equal(t, tc.original, f.Line.OriginalQuota)
		})
	}
}

func TestConsumptionSettlementReplacesOriginalDefault(t *testing.T) {
	before := consumptionDetail{
		Customer: customerMeters{Calls: 1}, Waiting: waitSettlement, FinalQuota: testQuota(7),
	}
	var daily consumptionDaily
	require.NoError(t, daily.apply(consumptionDetail{}, before))
	assert.Equal(t, testQuota(7), daily.OriginalQuota)
	assert.Zero(t, daily.MissingOriginal)

	after := fillConsumption(before, consumptionFact{Line: consumptionDetail{OriginalQuota: testQuota(0)}})
	require.NoError(t, daily.apply(before, after))
	assert.Equal(t, testQuota(0), daily.OriginalQuota)
	assert.Equal(t, testQuota(7), daily.FinalQuota)
	assert.Zero(t, daily.MissingOriginal)
}
