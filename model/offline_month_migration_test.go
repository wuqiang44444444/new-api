package model

import (
	"testing"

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
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxIdleConns(1)
	progress := func(phase string, value any) { t.Log(phase, value) }
	require.NoError(t, MaintainLogMonths(ctx, db, "inspect", progress))
	require.Error(t, MaintainLogMonths(ctx, db, "verify", progress))
	other, err := pool.Conn(ctx)
	require.NoError(t, err)
	defer other.Close()
	require.ErrorIs(t, MaintainLogMonths(ctx, db, "apply", progress), ErrLogMonthGate)
	require.NoError(t, other.Close())
	require.False(t, db.Migrator().HasTable("logs_prior"))

	require.False(t, db.Migrator().HasTable("billing_report_lines"))
	require.NoError(t, MaintainLogMonths(ctx, db, "apply", progress))
	require.NoError(t, MaintainLogMonths(ctx, db, "verify", progress))
	for _, table := range []string{"logs", "logs_prior"} {
		var count int64
		require.NoError(t, db.Table(table).Count(&count).Error)
		assert.EqualValues(t, 1, count, table)
	}
	require.NoError(t, db.Exec("UPDATE logs SET quota=88").Error)
	require.ErrorIs(t, MaintainLogMonths(ctx, db, "verify", progress), ErrLogMonthGate)
}
