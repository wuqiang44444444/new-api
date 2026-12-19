//go:build reportbench

package model

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Opt-in snapshot check. Never persist a copy of real customer details.
func TestBillingLocalPartitionedLogPages(t *testing.T) {
	dsn := os.Getenv("TEST_BILLING_COMPARISON_DSN")
	if dsn == "" {
		t.Skip("requires local partitioned snapshot")
	}
	cfg, err := pgx.ParseConfig(dsn)
	require.True(t, err == nil && cfg.RuntimeParams["default_transaction_read_only"] == "on")
	db, err := gorm.Open(postgresMigrationDialector{postgres.Dialector{Config: &postgres.Config{DSN: dsn, PreferSimpleProtocol: true}}}, &gorm.Config{Logger: logger.Discard})
	require.True(t, err == nil)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	oldDB, oldLogs := DB, LOG_DB
	oldKind, oldLogKind := common.MainDatabaseType(), common.LogDatabaseType()
	DB, LOG_DB = db, db
	common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)
	t.Cleanup(func() { DB, LOG_DB = oldDB, oldLogs; common.SetDatabaseTypes(oldKind, oldLogKind) })
	managed, err := managedLogParent(db)
	require.NoError(t, err)
	require.True(t, managed)
	edge := time.Date(2026, 12, 1, 0, 0, 0, 0, UsageAnalyticsZone())
	for _, at := range []time.Time{edge.AddDate(0, -1, 0), edge} {
		var plan []string
		require.NoError(t, db.Raw("EXPLAIN (COSTS OFF) SELECT id FROM logs WHERE created_at>=? AND created_at<?", at.Unix(), at.AddDate(0, 1, 0).Unix()).Scan(&plan).Error)
		scans := strings.Join(plan, " ")
		name := "logs_month_" + at.Format("200601")
		require.True(t, strings.Contains(scans, name) && !strings.Contains(strings.ReplaceAll(scans, name, ""), "logs_month_"))
	}
	filter := LogFilter{StartTimestamp: edge.AddDate(0, 0, -1).Unix(), EndTimestamp: edge.AddDate(0, 0, 1).Unix() - 1}
	var expected []struct {
		ID        int
		CreatedAt int64
	}
	require.NoError(t, db.Model(&Log{}).Select("id, created_at").Where("created_at BETWEEN ? AND ?", filter.StartTimestamp, filter.EndTimestamp).Order("created_at DESC, id DESC").Find(&expected).Error)
	require.NotEmpty(t, expected)
	token := "start"
	seen := 0
	for page := 1; (page-1)*100 < len(expected); page++ {
		result, err := GetNumberedUsageLogPage(t.Context(), 0, filter, token, page, 100, 0, common.RoleAdminUser)
		require.NoError(t, err)
		require.EqualValues(t, len(expected), result.Total)
		for _, row := range result.Items {
			require.True(t, seen < len(expected) && row.Id == expected[seen].ID && row.CreatedAt == expected[seen].CreatedAt)
			seen++
		}
		token = result.PageSnapshot
	}
	require.Len(t, expected, seen)
	t.Logf("pruned_months=2 matched=%d", seen)
}
