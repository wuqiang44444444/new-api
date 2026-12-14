//go:build yuan_gateway_local_dev

package model

import (
	"os"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func localReportStore(t *testing.T) (*gorm.DB, int64) {
	t.Helper()
	dsn := os.Getenv("TEST_BILLING_REPORT_DSN")
	if dsn == "" {
		t.Skip("requires a fresh isolated PostgreSQL container per test")
	}
	cfg, err := pgx.ParseConfig(dsn)
	require.NoError(t, err)
	if cfg.Database != "yuan_gateway_dev" || cfg.Host != "127.0.0.1" || cfg.Port != 5432 || len(cfg.Fallbacks) != 0 || cfg.RuntimeParams["application_name"] != "yuan-gateway-dev" {
		t.Skip("requires isolated PostgreSQL on container loopback")
	}
	conn, err := pgx.ConnectConfig(t.Context(), cfg)
	require.NoError(t, err)
	var empty bool
	err = conn.QueryRow(t.Context(), "SELECT NOT EXISTS (SELECT FROM pg_class WHERE relnamespace='public'::regnamespace)").Scan(&empty)
	require.NoError(t, conn.Close(t.Context()))
	require.NoError(t, err)
	require.True(t, empty, "each test requires a separate empty database")
	db, start, _ := setupBillingReportTest(t)
	t.Setenv("SQL_DSN", dsn)
	t.Setenv("BILLING_MONTH_MIGRATION", "1")
	oldMaster, paused := common.IsMasterNode, BillingStatementsPaused()
	t.Cleanup(func() { common.IsMasterNode = oldMaster; statementPause.Store(paused) })
	common.IsMasterNode = true
	require.ErrorIs(t, statementLayoutReady(db), ErrBillingMonthGate)
	return db, start
}

func TestPostgresLocalEmptyReportMonths(t *testing.T) {
	db, start := localReportStore(t)
	PauseBillingStatements()
	require.NoError(t, prepareLocalReportMonths())
	require.NoError(t, statementLayoutReady(db))
	assert.True(t, BillingStatementsPaused(), "only handoff can enable reports")
	row := Log{CreatedAt: start, UserId: 7}
	require.NoError(t, db.Create(&row).Error)
	assert.Equal(t, 1, row.Id)
	var months int64
	require.NoError(t, db.Raw("SELECT count(*) FROM pg_inherits WHERE inhparent='logs'::regclass").Scan(&months).Error)
	assert.EqualValues(t, 7, months, "six online months plus fallback")
}

func TestPostgresLocalReportMonthsRestart(t *testing.T) {
	db, start := localReportStore(t)
	require.NoError(t, db.Create(&Log{UserId: 7, Type: LogTypeConsume, CreatedAt: start + 1, Quota: 87, ModelName: "fixture"}).Error)
	require.NoError(t, BuildBillingReportDay(t.Context(), start, "billing-test", "runner", nil, nil))
	var head billingReportHead
	require.NoError(t, db.First(&head).Error)
	PauseBillingStatements()
	other, err := pgx.Connect(t.Context(), os.Getenv("TEST_BILLING_REPORT_DSN"))
	require.NoError(t, err)
	assert.ErrorIs(t, prepareLocalReportMonths(), ErrBillingMonthGate)
	require.NoError(t, other.Close(t.Context()))
	require.False(t, db.Migrator().HasTable("logs_prior"))

	stage := dailyReportStage{Start: start, Kind: DailyReportUsage, Generation: "pending"}
	require.NoError(t, db.Create(&stage).Error)
	require.ErrorIs(t, prepareLocalReportMonths(), ErrLogMonthGate)
	require.False(t, db.Migrator().HasTable("logs_prior"))
	require.NoError(t, db.Delete(&stage).Error)
	// Interrupt between the independently committed table swaps.
	require.NoError(t, db.Exec("CREATE TABLE billing_report_lines_candidate (id int)").Error)
	require.ErrorIs(t, prepareLocalReportMonths(), ErrBillingMonthGate)
	require.True(t, db.Migrator().HasTable("logs_prior"))
	require.False(t, db.Migrator().HasTable("billing_report_lines_prior"))
	require.ErrorIs(t, statementLayoutReady(db), ErrBillingMonthGate)
	require.NoError(t, db.Exec("DROP TABLE billing_report_lines_candidate").Error)
	require.NoError(t, db.Create(&usageReportDayRow{Generation: "usage", UserID: -1, Payload: "{}"}).Error)
	require.NoError(t, db.Create(&dailyReportExportReference{Generation: "usage", JobID: "export"}).Error)
	require.NoError(t, db.Create(&Log{CreatedAt: start + 2, UserId: 7}).Error)
	require.NoError(t, prepareLocalReportMonths())
	require.NoError(t, statementLayoutReady(db))
	require.NoError(t, prepareLocalReportMonths())
	require.NoError(t, statementLayoutReady(db))
	var rows int64
	for table, want := range map[string]int64{
		"logs_prior": 1, "logs": 2, "billing_report_lines_prior": 1, "billing_report_lines": 1,
		"billing_report_generations": 1, "daily_report_export_references": 1,
	} {
		require.NoError(t, db.Table(table).Count(&rows).Error)
		assert.Equal(t, want, rows, table)
	}
	var after billingReportHead
	require.NoError(t, db.First(&after).Error)
	assert.Equal(t, head, after)
}
