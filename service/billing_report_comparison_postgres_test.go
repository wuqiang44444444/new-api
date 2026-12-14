//go:build reportbench

package service

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Separate from the mutable replay harness. Run alone on a read-only local
// development snapshot. Never migrate, initialize the gateway or log raw rows.
func TestBillingComparisonLocal(t *testing.T) {
	dsn := os.Getenv("TEST_BILLING_COMPARISON_DSN")
	if dsn == "" {
		t.Skip("requires a read-only local PostgreSQL copy")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	require.True(t, err == nil, "cannot connect to comparison database")
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	var readonly bool
	require.NoError(t, db.Raw("SELECT current_setting('transaction_read_only') = 'on'").Scan(&readonly).Error)
	require.True(t, readonly)
	oldMain, oldLogs := model.DB, model.LOG_DB
	oldMainType, oldLogType := common.MainDatabaseType(), common.LogDatabaseType()
	t.Cleanup(func() { model.DB, model.LOG_DB = oldMain, oldLogs; common.SetDatabaseTypes(oldMainType, oldLogType) })
	model.DB, model.LOG_DB = db, db
	common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	for _, fixture := range []struct {
		date          string
		head          bool
		debits, gross int64
	}{
		{"2026-11-30", true, 330, 22644087},
		{"2026-12-01", true, 59, 4690642},
		{"2026-12-02", true, 0, 0},
		{"2026-12-06", false, 0, 0},
	} {
		date := fixture.date
		day, err := time.ParseInLocation(time.DateOnly, date, model.UsageAnalyticsZone())
		require.NoError(t, err)
		result, err := model.CompareBillingReportDay(model.WithLowPriorityDailyReport(ctx), day.Unix(), func(log *model.Log, row *model.CustomerExportRow) {
			attachCustomerExportBillingExplanation(log, row, common.QuotaPerUnit)
		})
		require.NoError(t, err)
		var diff model.BillingDayDifference
		for _, user := range result.ByUser {
			diff.MissingSource += user.MissingSource
			diff.MissingProjection += user.MissingProjection
			diff.Changed += user.Changed
			diff.UnreadableReference += user.UnreadableReference
			diff.Debits += user.Debits
			diff.Gross += user.Gross
		}
		require.Equal(t, fixture.head, result.Previous != "", date)
		require.False(t, result.ConflictingOwners, date)
		require.Equal(t, fixture.debits, diff.Debits, date)
		require.Equal(t, fixture.gross, diff.Gross, date)
		require.Zero(t, diff.MissingSource+diff.MissingProjection+diff.Changed+diff.UnreadableReference, date)
		t.Logf("day=%s head=%t incomplete=%t ownership_conflict=%t rows=%d debits=%d gross=%d missing_source=%d missing_projection=%d changed=%d unreadable=%d", date, result.Previous != "", result.Incomplete, result.ConflictingOwners, result.Rows, diff.Debits, diff.Gross, diff.MissingSource, diff.MissingProjection, diff.Changed, diff.UnreadableReference)
	}
}
