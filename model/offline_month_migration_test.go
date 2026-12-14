package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPostgresOfflineMonthMigration(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	if db.Dialector.Name() != "postgres" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := t.Context()
	require.NoError(t, db.Create(&Channel{Id: 21, Name: "fixture"}).Error)
	require.NoError(t, db.Create(&Log{UserId: 7, ChannelId: 21, TokenId: 4, Type: LogTypeConsume, Quota: 87, CreatedAt: start, ModelName: "fixture", RequestId: "before"}).Error)
	require.NoError(t, BuildBillingReportDay(ctx, start, "billing-test", "runner", nil, nil))
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxIdleConns(1)
	progress := func(phase string, value any) { t.Log(phase, value) }
	require.NoError(t, RunOfflineMonthMigration(ctx, db, "inspect", progress))
	require.Error(t, RunOfflineMonthMigration(ctx, db, "verify", progress))
	other, err := pool.Conn(ctx)
	require.NoError(t, err)
	defer other.Close()
	require.ErrorIs(t, RunOfflineMonthMigration(ctx, db, "apply", progress), ErrLogMonthGate)
	require.NoError(t, other.Close())
	require.False(t, db.Migrator().HasTable("logs_prior"))

	// Simulate a failure after the first table was committed. No retained
	// copy may be replaced when the operator retries the same command.
	conflict := "billing_lines_" + time.Unix(start, 0).In(UsageAnalyticsZone()).Format("200601")
	require.NoError(t, db.Exec("CREATE TABLE "+conflict+" (id integer)").Error)
	require.Error(t, RunOfflineMonthMigration(ctx, db, "apply", progress))
	require.True(t, db.Migrator().HasTable("logs_prior"))
	require.False(t, db.Migrator().HasTable("billing_report_lines_prior"))
	require.NoError(t, db.Exec("DROP TABLE "+conflict).Error)
	require.NoError(t, RunOfflineMonthMigration(ctx, db, "apply", progress))
	require.NoError(t, RunOfflineMonthMigration(ctx, db, "verify", progress))
	require.NoError(t, RunOfflineMonthMigration(ctx, db, "apply", progress))
	for _, table := range []string{"logs", "logs_prior", "billing_report_lines", "billing_report_lines_prior"} {
		var count int64
		require.NoError(t, db.Table(table).Count(&count).Error)
		assert.EqualValues(t, 1, count, table)
	}
	require.NoError(t, db.Exec("UPDATE logs SET quota=88").Error)
	require.ErrorIs(t, RunOfflineMonthMigration(ctx, db, "verify", progress), ErrLogMonthGate)
	require.ErrorIs(t, RunOfflineMonthMigration(ctx, db, "apply", progress), ErrLogMonthGate)
}
