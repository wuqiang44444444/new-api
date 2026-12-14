package model

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPostgresLogMonthRolling(t *testing.T) {
	db, _, _ := setupBillingReportTest(t)
	if db.Dialector.Name() != "postgres" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := t.Context()
	zero := time.Unix(naturalMonthStartAt(time.Now().Unix()), 0).In(UsageAnalyticsZone())
	current := Log{UserId: 7, CreatedAt: zero.Unix(), Quota: 41, RequestId: "first"}
	require.NoError(t, db.Create(&current).Error)
	require.NoError(t, MaintainLogMonths(ctx, db, "apply", func(string, any) {}))
	next := zero.AddDate(0, 1, 0)
	future := zero.AddDate(0, 3, 0)
	key := future.Format("200601")
	layout, err := InspectLogMonthCoverage(ctx, db, next)
	require.NoError(t, err)
	require.Equal(t, []string{key}, layout.Missing)
	reader := db.Begin()
	require.NoError(t, reader.Error)
	defer reader.Rollback()
	require.NoError(t, reader.Exec("LOCK TABLE logs_month_fallback IN ACCESS SHARE MODE").Error)
	attempt := db.Begin()
	require.NoError(t, attempt.Error)
	defer attempt.Rollback()
	err = ensureLogMonth(ctx, attempt, next, key, false, func() bool { return true })
	var pg *pgconn.PgError
	require.ErrorAs(t, err, &pg)
	require.Equal(t, "55P03", pg.Code)
	require.False(t, db.Migrator().HasTable("logs_month_"+key))
	concurrent := Log{UserId: 7, CreatedAt: zero.Unix() + 1, Quota: 88, RequestId: "concurrent"}
	during, cancelDuring := context.WithTimeout(ctx, time.Second)
	defer cancelDuring()
	require.NoError(t, db.WithContext(during).Create(&concurrent).Error)
	require.NoError(t, attempt.Rollback().Error)
	require.NoError(t, reader.Rollback().Error)
	liveReader := db.Begin()
	require.NoError(t, liveReader.Error)
	defer liveReader.Rollback()
	require.NoError(t, liveReader.Exec("LOCK TABLE logs_month_"+zero.Format("200601")+" IN ACCESS SHARE MODE").Error)
	// Keep the real ATTACH transaction open. A writer targeting an existing
	// partition must be able to commit before maintenance releases its lock.
	maintenance := db.Begin()
	require.NoError(t, maintenance.Error)
	defer maintenance.Rollback()
	require.NoError(t, ensureLogMonth(ctx, maintenance, next, key, false, func() bool { return true }))
	write, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	late := Log{UserId: 7, CreatedAt: zero.Unix() - 1, Quota: 37, RequestId: "late"}
	require.NoError(t, db.WithContext(write).Create(&late).Error)
	require.NoError(t, maintenance.Commit().Error)
	require.NoError(t, liveReader.Rollback().Error)
	require.NoError(t, db.AutoMigrate(&Log{}))
	require.NoError(t, ensureLogMonth(ctx, db, next, key, false, func() bool { return true }))
	boundary := Log{UserId: 7, CreatedAt: future.Unix(), Quota: 44, RequestId: "edge"}
	require.NoError(t, db.Create(&boundary).Error)
	gap := future.AddDate(0, 1, 0)
	fallback := Log{UserId: 7, CreatedAt: gap.Unix(), Quota: 99, Other: "keep", RequestId: "missing"}
	require.NoError(t, db.Create(&fallback).Error)
	gapKey := gap.Format("200601")
	require.ErrorIs(t, ensureLogMonth(ctx, db, future, gapKey, false, func() bool { return true }), ErrLogMonthGate)
	require.ErrorIs(t, ensureLogMonth(ctx, db, gap, gap.AddDate(0, -4, 0).Format("200601"), true, nil), ErrLogMonthGate)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxIdleConns(1)
	require.NoError(t, db.Create(&dailyReportStage{Start: gap.Unix(), Kind: DailyReportBilling}).Error)
	require.ErrorIs(t, ensureLogMonth(ctx, db, gap, gapKey, true, nil), ErrLogMonthGate)
	require.NoError(t, db.Where("start = ?", gap.Unix()).Delete(&dailyReportStage{}).Error)
	rollback := db.Begin()
	require.NoError(t, rollback.Error)
	defer rollback.Rollback()
	require.NoError(t, ensureLogMonth(ctx, rollback, gap, gapKey, true, nil))
	require.NoError(t, rollback.Rollback().Error)
	require.False(t, db.Migrator().HasTable("logs_month_"+gapKey))
	var kept Log
	require.NoError(t, db.Table("logs_month_fallback").Where("id = ?", fallback.Id).Take(&kept).Error)
	assert.Equal(t, fallback, kept)
	refill := Log{UserId: 8, CreatedAt: gap.Unix(), Quota: 17, RequestId: "refill"}
	require.NoError(t, db.Create(&refill).Error)
	require.NoError(t, ensureLogMonth(ctx, db, future, gap.AddDate(0, 1, 0).Format("200601"), false, func() bool { return true }))
	require.NoError(t, ensureLogMonth(ctx, db, gap, gapKey, true, nil))
	var restored Log
	require.NoError(t, db.Table("logs_month_"+gapKey).Where("id = ?", fallback.Id).Take(&restored).Error)
	assert.Equal(t, fallback, restored)
	var total int64
	require.NoError(t, db.Table("logs_month_fallback").Count(&total).Error)
	assert.Zero(t, total)
	var events []Log
	require.NoError(t, db.Order("id").Find(&events).Error)
	require.Equal(t, []Log{current, concurrent, late, boundary, fallback, refill}, events)

	// A lower ID can commit after the first page. A fresh token must include
	// it, while the old token must never grant access to another user.
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	low := Log{UserId: 7, CreatedAt: zero.Unix() - 1, Quota: 51, RequestId: "lower"}
	high := Log{UserId: 7, CreatedAt: zero.Unix(), Quota: 53, RequestId: "upper"}
	require.NoError(t, tx.Create(&low).Error)
	require.NoError(t, db.Create(&high).Error)
	require.Less(t, low.Id, high.Id)
	filter := LogFilter{StartTimestamp: zero.Unix() - 1, EndTimestamp: zero.Unix() + 1}
	prior, err := GetNumberedUsageLogPage(ctx, 7, filter, "start", 1, 2, 0, common.RoleCommonUser)
	require.NoError(t, err)
	require.EqualValues(t, 4, prior.Total)
	require.NoError(t, tx.Commit().Error)
	_, err = GetNumberedUsageLogPage(ctx, 8, filter, prior.PageSnapshot, 2, 2, 0, common.RoleCommonUser)
	require.Error(t, err)
	var ids []string
	token := "start"
	for n := 1; n <= 3; n++ {
		page, err := GetNumberedUsageLogPage(ctx, 7, filter, token, n, 2, 0, common.RoleCommonUser)
		require.NoError(t, err)
		require.EqualValues(t, 5, page.Total)
		for _, v := range page.Items {
			ids = append(ids, v.RequestId)
		}
		token = page.PageSnapshot
	}
	assert.Equal(t, []string{"upper", "lower", "late", "concurrent", "first"}, ids)
}
