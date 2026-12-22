package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPostgresOfflineLogMonthCutover(t *testing.T) {
	db, _, _ := setupBillingReportTest(t)
	if db.Dialector.Name() != "postgres" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := t.Context()
	at := naturalMonthStartAt(time.Now().Unix())
	progress := func(phase string, v any) { t.Log(phase, v) }
	require.NoError(t, db.Create(&[]Log{{Id: 100, CreatedAt: at - 1, UserId: 7, Quota: 100, Other: "retained"}, {Id: 20, CreatedAt: at, UserId: 8, Quota: 77}}).Error)
	require.NoError(t, db.Exec("SELECT setval(pg_get_serial_sequence('logs','id'),800)").Error)
	require.NoError(t, db.Exec("CREATE TABLE daily_report_stages (id integer)").Error)
	require.NoError(t, db.Exec("INSERT INTO daily_report_stages VALUES (1)").Error)
	require.ErrorIs(t, MaintainLogMonths(ctx, db, "apply", progress), ErrLogMonthGate)
	require.NoError(t, db.Exec("DROP TABLE daily_report_stages").Error)
	// Force a conflict after copying. The whole failed attempt must roll back.
	require.NoError(t, db.Exec("CREATE TABLE prior_idx_created_at_id (x int)").Error)
	require.Error(t, MaintainLogMonths(ctx, db, "apply", progress))
	require.False(t, db.Migrator().HasTable("logs_month_candidate"))
	require.NoError(t, db.Exec("DROP TABLE prior_idx_created_at_id").Error)
	require.NoError(t, MaintainLogMonths(ctx, db, "apply", progress))
	require.NoError(t, MaintainLogMonths(ctx, db, "verify", progress))
	require.ErrorIs(t, MaintainLogMonths(ctx, db, "apply", progress), ErrLogMonthGate)
	for range 2 {
		require.NoError(t, db.AutoMigrate(&Log{}))
		require.NoError(t, migrateBillingStatementLogIndex(db))
	}
	require.Error(t, db.Create(&Log{Id: 100, CreatedAt: at + 1}).Error)
	late := Log{CreatedAt: at - 5, UserId: 7, Quota: 6}
	require.NoError(t, db.Create(&late).Error)
	assert.Equal(t, 801, late.Id)
	require.NoError(t, db.Model(&Log{}).Where("id = ?", 100).UpdateColumn("other", "changed").Error)
	require.ErrorIs(t, MaintainLogMonths(ctx, db, "rollback", progress), ErrLogMonthGate)
	require.NoError(t, db.Model(&Log{}).Where("id = ?", 100).UpdateColumn("other", "retained").Error)
	require.NoError(t, MaintainLogMonths(ctx, db, "rollback", progress))
	var original Log
	require.NoError(t, db.First(&original, late.Id).Error)
	assert.Equal(t, late.Quota, original.Quota)
	next := Log{CreatedAt: at + 1, UserId: 8}
	require.NoError(t, db.Create(&next).Error)
	assert.Greater(t, next.Id, late.Id)
}
