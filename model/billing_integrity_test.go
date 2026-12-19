package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBillingInventoryUsesOnlyOriginalSources(t *testing.T) {
	db, start, end := setupBillingReportTest(t)
	require.NoError(t, db.AutoMigrate(&BillingStatementRetention{}))
	end = start + billingReportDaySeconds
	require.NoError(t, db.Create(&[]Log{{Type: LogTypeConsume, UserId: 7, CreatedAt: start}, {Type: LogTypeRefund, UserId: 7, CreatedAt: end}}).Error)
	first, err := InspectBillingInventory(t.Context(), db, start, end)
	require.NoError(t, err)
	assert.EqualValues(t, 1, first.LogCount)
	assert.Equal(t, start, first.FirstLog)
	second, err := InspectBillingInventory(t.Context(), db, end, end+billingReportDaySeconds)
	require.NoError(t, err)
	assert.EqualValues(t, 1, second.LogCount)
	assert.Equal(t, end, second.LastLog)
	assert.NotEqual(t, first.LogIdentities, second.LogIdentities)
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
