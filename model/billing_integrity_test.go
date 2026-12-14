package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBillingInventoryReconcilesBothDirections(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	require.NoError(t, db.AutoMigrate(&BillingStatementRetention{}, &BillingStatementArtifact{}, &BillingStatementVersion{}))
	ctx := t.Context()
	require.NoError(t, db.Create(&Channel{Id: 21, Name: "fixture"}).Error)
	original := Log{Type: LogTypeConsume, UserId: 7, ChannelId: 21, TokenId: 4, CreatedAt: start, Quota: 100}
	require.NoError(t, db.Create(&original).Error)
	require.NoError(t, db.Create(&Log{Type: LogTypeRefund, UserId: 7, ChannelId: 21, TokenId: 4, CreatedAt: start, Quota: 17}).Error)
	require.NoError(t, db.Create(&Log{Type: LogTypeConsume, UserId: 7, ChannelId: 21, CreatedAt: start, TokenName: "Model test", Content: "Model test", Quota: 999}).Error)
	require.NoError(t, BuildBillingReportDay(ctx, start, "billing-test", "runner", nil, nil))
	end := start + billingReportDaySeconds
	initial, err := InspectBillingInventory(ctx, db, start, end)
	require.NoError(t, err)
	require.Len(t, initial.Days, 1)
	day := initial.Days[0]
	require.True(t, day.Consistent())
	assert.EqualValues(t, 3, initial.LogCount)
	assert.EqualValues(t, 100, day.Gross)
	assert.EqualValues(t, 17, day.Returned)
	repeat, err := InspectBillingInventory(ctx, db, start, end)
	require.NoError(t, err)
	assert.Equal(t, initial, repeat)
	// Move the old row out of scope and add an equal charge. No deletion
	// is necessary to exercise both orphan directions at the same net amount.
	require.NoError(t, db.Model(&original).UpdateColumn("created_at", end).Error)
	replacement := original
	replacement.Id, replacement.CreatedAt = 0, start
	require.NoError(t, db.Create(&replacement).Error)
	require.NoError(t, db.Model(&billingReportLine{}).Where("log_type = ?", LogTypeRefund).UpdateColumn("user_id", 8).Error)
	drift, err := InspectBillingInventory(ctx, db, start, end+billingReportDaySeconds)
	require.NoError(t, err)
	assert.NotEqual(t, initial.LogIdentities, drift.LogIdentities)
	assert.Equal(t, initial.ReportHeads, drift.ReportHeads)
	diff := drift.Days[0]
	assert.False(t, diff.Consistent())
	assert.Equal(t, day.Gross, diff.Gross)
	assert.EqualValues(t, 1, diff.MissingSource)
	assert.EqualValues(t, 1, diff.MissingProjection)
	assert.EqualValues(t, 1, diff.Changed)
	assert.False(t, drift.Days[1].Published)
	assert.EqualValues(t, 1, drift.Days[1].MissingProjection)
}

func TestPostgresBillingDatabaseBlockers(t *testing.T) {
	db, _, _ := setupBillingReportTest(t)
	if db.Dialector.Name() != "postgres" {
		t.Skip("requires the isolated PostgreSQL fixture")
	}
	holder := db.Begin()
	require.NoError(t, holder.Error)
	defer holder.Rollback()
	var pid int
	require.NoError(t, holder.Raw("SELECT pg_backend_pid()").Row().Scan(&pid))
	require.NoError(t, lockForUpdate(holder).Where("id = ?", 7).Take(&User{}).Error)
	done := make(chan error, 1)
	go func() {
		done <- lockForUpdate(db.WithContext(t.Context())).Where("id = ?", 7).Take(&User{}).Error
	}()
	require.Eventually(t, func() bool {
		h, err := InspectBillingDatabase(t.Context(), db)
		if err != nil || h.Waiting == 0 || h.LockWaiters == 0 {
			return false
		}
		for _, pair := range h.Blockers {
			if pair.BlockingPID == pid && pair.WaitingPID != pid && pair.WaitingPID > 0 {
				return true
			}
		}
		return false
	}, 3*time.Second, 20*time.Millisecond)
	require.NoError(t, holder.Rollback().Error)
	require.NoError(t, <-done)
	h, err := InspectBillingDatabase(t.Context(), db)
	require.NoError(t, err)
	assert.Empty(t, h.Blockers)
	assert.Zero(t, h.Waiting)
	assert.Zero(t, h.LockWaiters)
}
