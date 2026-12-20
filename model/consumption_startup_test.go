package model

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConsumptionStartupDatabase(t *testing.T) {
	t.Setenv("TEST_BILLING_REPORT_DSN", os.Getenv("TEST_CONSUMPTION_CONCURRENCY_DSN"))
	db := consumptionFixture(t)
	tables, err := db.Migrator().GetTables()
	require.NoError(t, err)
	require.Empty(t, tables, "requires empty disposable database")
	ctx := t.Context()
	now := time.Date(2027, 1, 1, 1, 0, 0, 0, UsageAnalyticsZone())
	yesterday := consumptionDate(now.Unix()) - 86400
	require.NoError(t, db.Migrator().CreateTable(&Log{}, &UpstreamUsageReceipt{}, &UpstreamUsageBinding{}, &BillingStatementRetention{}))
	original := Log{CreatedAt: now.AddDate(0, -6, 0).Unix(), UserId: 5, Quota: 37, RequestId: "first"}
	require.NoError(t, db.Create(&original).Error)
	pg, err := consumptionPartitioned(db)
	require.NoError(t, err)
	if pg {
		require.NoError(t, db.Exec("SELECT setval('logs_id_seq',900,false)").Error)
		// A collision aborts the entire transaction, including candidate DDL.
		require.NoError(t, db.Exec("CREATE TABLE prior_idx_logs_request_id (id bigint)").Error)
		require.Error(t, prepareConsumptionStorage(ctx, db, db, now))
		require.False(t, db.Migrator().HasTable("logs_month_candidate"))
		require.False(t, db.Migrator().HasTable(&consumptionDay{}))
		require.NoError(t, db.Exec("ALTER TABLE prior_idx_logs_request_id RENAME TO retained_unrelated").Error)
	}
	require.NoError(t, prepareConsumptionStorage(ctx, db, db, now))
	require.NoError(t, db.Create(&consumptionDay{Day: yesterday, PublishedAt: now.Unix()}).Error)
	second := Log{CreatedAt: now.Unix(), Quota: 9}
	require.NoError(t, db.Create(&second).Error)
	require.Greater(t, second.Id, original.Id)
	require.NoError(t, prepareConsumptionStorage(ctx, db, db, now))
	var rows []Log
	require.NoError(t, db.Order("id").Find(&rows).Error)
	require.Len(t, rows, 2)
	assert.Equal(t, original, rows[0])
	assert.Equal(t, second, rows[1])
	var head consumptionDay
	require.NoError(t, db.Take(&head).Error)
	assert.Equal(t, now.Unix(), head.PublishedAt)
	require.False(t, db.Migrator().HasTable("billing_report_lines"))
	if !pg {
		return
	}
	assert.Equal(t, 900, second.Id)
	source := context.WithValue(ctx, usageReportSourceKey{}, usageReportSource{main: db, logs: db})
	require.NoError(t, PrebuildConsumptionMonths(source, now, func() bool { t.Fatal("existing leaves need no DDL admission"); return false }))
	require.ErrorIs(t, PrebuildConsumptionMonths(source, now.AddDate(0, 1, 0), func() bool { return false }), ErrDailyReportResourcePressure)
	var saved []Log
	require.NoError(t, db.Table("logs_prior").Find(&saved).Error)
	assert.Equal(t, []Log{original}, saved)
	errs := make(chan error, 2)
	for range 2 {
		go func() { errs <- prepareConsumptionStorage(ctx, db, db, now.AddDate(0, 6, 0)) }()
	}
	for range 2 {
		require.NoError(t, <-errs)
	}
	online, err := InspectLogMonthCoverage(ctx, db, now.AddDate(0, 6, 0))
	require.NoError(t, err)
	assert.Empty(t, online.Missing)
	// A detached historical leaf outside the rolling window still matters.
	require.NoError(t, db.Exec("ALTER TABLE logs DETACH PARTITION logs_month_202608").Error)
	_, err = PrebuildLogMonths(source, now.AddDate(0, 6, 0), func() bool { t.Fatal("discontinuous log storage must not run DDL"); return false })
	require.ErrorIs(t, err, ErrLogMonthGate)
	require.ErrorIs(t, prepareConsumptionStorage(ctx, db, db, now.AddDate(0, 6, 0)), errLogPartitionUnsafe)
	require.True(t, db.Migrator().HasTable("logs_month_202608"))
	august := time.Date(2026, 8, 1, 0, 0, 0, 0, UsageAnalyticsZone())
	require.NoError(t, db.Exec(fmt.Sprintf("ALTER TABLE logs ATTACH PARTITION logs_month_202608 FOR VALUES FROM (%d) TO (%d)", august.Unix(), august.AddDate(0, 1, 0).Unix())).Error)
	require.NoError(t, prepareConsumptionStorage(ctx, db, db, now.AddDate(0, 6, 0)))
	require.NoError(t, prepareConsumptionSchema(db, original.CreatedAt, original.CreatedAt, true))
	require.NoError(t, db.Exec("ALTER TABLE consumption_details DETACH PARTITION consumption_details_202612").Error)
	require.NoError(t, db.Exec("ALTER TABLE consumption_details_202612 RENAME TO retained_december").Error)
	require.ErrorIs(t, prepareConsumptionStorage(ctx, db, db, now.AddDate(0, 6, 0)), errConsumptionPartition)
	require.ErrorIs(t, prepareConsumptionStorage(ctx, db, db, now), errConsumptionPartition)
	assert.False(t, db.Migrator().HasTable("consumption_details_202612"))
}

func TestConsumptionFreshSplitStorage(t *testing.T) {
	main, logs := consumptionFixture(t), consumptionFixture(t)
	require.NoError(t, main.Migrator().CreateTable(&UpstreamUsageReceipt{}, &UpstreamUsageBinding{}, &BillingStatementRetention{}))
	now := time.Now()
	require.NoError(t, prepareConsumptionStorage(t.Context(), main, logs, now))
	assert.False(t, main.Migrator().HasTable(&Log{}))
	assert.False(t, logs.Migrator().HasTable(&consumptionDay{}))
	empty := consumptionFixture(t)
	require.ErrorIs(t, prepareConsumptionStorage(t.Context(), main, empty, now), errLogPartitionUnsafe)
	assert.False(t, empty.Migrator().HasTable(&Log{}))
}

func TestConsumptionLogsRejectMissingEvidence(t *testing.T) {
	db := consumptionFixture(t)
	require.NoError(t, db.Migrator().CreateTable(&Log{}))
	require.NoError(t, db.Create(&Log{CreatedAt: 1, Quota: 80}).Error)
	require.NoError(t, db.Exec("ALTER TABLE logs RENAME COLUMN quota TO historical_amount").Error)
	require.ErrorIs(t, prepareConsumptionLogs(t.Context(), db, time.Now(), false), errLogPartitionUnsafe)
	assert.False(t, db.Migrator().HasColumn(&Log{}, "Quota"))
	var original int
	require.NoError(t, db.Table("logs").Pluck("historical_amount", &original).Error)
	assert.Equal(t, 80, original)
}

func TestConsumptionIncompleteRestore(t *testing.T) {
	db := consumptionFixture(t)
	require.NoError(t, checkConsumptionEvidenceTables(db))
	require.NoError(t, db.Migrator().CreateTable(&consumptionDetail{}, &UpstreamUsageReceipt{}, &UpstreamUsageBinding{}, &BillingStatementRetention{}))
	require.ErrorIs(t, checkConsumptionEvidenceTables(db), errConsumptionPartition)
	require.False(t, db.Migrator().HasTable(&ProviderURLGroupDisplayName{}))
}

func TestConsumptionStartupRecovery(t *testing.T) {
	t.Setenv("TEST_BILLING_REPORT_DSN", os.Getenv("TEST_CONSUMPTION_CONCURRENCY_DSN"))
	db := consumptionFixture(t)
	pg, err := consumptionPartitioned(db)
	require.NoError(t, err)
	if !pg {
		t.Skip("requires an empty PostgreSQL partition database")
	}
	tables, err := db.Migrator().GetTables()
	require.NoError(t, err)
	require.Empty(t, tables)
	require.NoError(t, db.Migrator().CreateTable(&Log{}, &UpstreamUsageReceipt{}, &UpstreamUsageBinding{}, &BillingStatementRetention{}, &SystemTask{}, &SystemTaskLock{}, &SystemInstance{}, &BillingStatementMaintenance{}, &BillingStatementAudit{}, &CustomerExportJob{}, &CustomerExportSlot{}, &ResourceAlertEpisode{}, &ResourceAlertDelivery{}))
	require.NoError(t, db.Create(&BillingStatementMaintenance{ID: billingStatementMaintenanceRowID}).Error)
	now := time.Now().In(UsageAnalyticsZone())
	original := Log{CreatedAt: now.Unix() - 100, UserId: 7, Quota: 37, RequestId: "keep"}
	require.NoError(t, db.Create(&original).Error)
	start := func() error { return PrepareConsumption(t.Context(), db, db, now) }
	oid := func(name string) int64 {
		var id int64
		require.NoError(t, db.Raw("SELECT to_regclass(?)::oid::bigint", name).Scan(&id).Error)
		require.Positive(t, id)
		return id
	}
	prior := oid("logs")
	// This reader is compatible with the copy's initial SHARE lock. It
	// prevents only the final switch to ACCESS EXCLUSIVE.
	reader := db.Begin()
	require.NoError(t, reader.Error)
	t.Cleanup(func() { reader.Rollback() })
	require.NoError(t, reader.Exec("LOCK TABLE logs IN ACCESS SHARE MODE").Error)
	var conflict *pgconn.PgError
	require.ErrorAs(t, start(), &conflict)
	assert.Equal(t, "55P03", conflict.Code)
	assert.Equal(t, prior, oid("logs"))
	assert.False(t, db.Migrator().HasTable("logs_month_candidate"))
	assert.False(t, db.Migrator().HasTable("logs_prior"))
	var retained Log
	require.NoError(t, db.Take(&retained).Error)
	assert.Equal(t, original, retained)
	require.NoError(t, reader.Rollback().Error)

	leaf := "consumption_details_" + now.Format("200601")
	require.NoError(t, db.Exec("CREATE TABLE "+leaf+" (id bigint)").Error)
	require.Error(t, start())
	active := oid("logs")
	require.NotEqual(t, prior, active)
	require.Equal(t, prior, oid("logs_prior"))
	require.False(t, db.Migrator().HasTable(&consumptionDay{}))
	require.NoError(t, db.Exec("ALTER TABLE "+leaf+" RENAME TO unrelated").Error)
	require.NoError(t, db.Create(&ResourceAlertEpisode{ID: 1, Resource: PersonalUsageReportMail}).Error)
	require.NoError(t, db.Create(&ResourceAlertDelivery{ID: 1, EpisodeID: 1, Status: MailDeliverySending, LeaseUntil: now.Unix() + 3600}).Error)
	require.ErrorIs(t, start(), ErrBillingStatementMaintenanceActive)
	partition := oid(leaf)
	var count int64
	require.NoError(t, db.Model(&BillingStatementAudit{}).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, db.Model(&ResourceAlertDelivery{}).Where("id=1").Update("lease_until", 0).Error)
	require.NoError(t, start())
	require.NoError(t, db.Create(&SystemTaskLock{Type: UsageReportTaskType, TaskID: "current", LockedBy: "owner", LockedUntil: now.Unix() + 3600}).Error)
	require.NoError(t, start())
	assert.Equal(t, prior, oid("logs_prior"))
	assert.Equal(t, active, oid("logs"))
	assert.Equal(t, partition, oid(leaf))
	for _, table := range []string{"logs", "logs_prior"} {
		var rows []Log
		require.NoError(t, db.Table(table).Find(&rows).Error)
		assert.Equal(t, []Log{original}, rows)
	}
	require.NoError(t, db.Model(&BillingStatementAudit{}).Where("action=?", "consumption_handoff").Count(&count).Error)
	assert.EqualValues(t, 1, count)
	require.NoError(t, db.Model(&SystemTaskLock{}).Where("task_id=?", "current").Count(&count).Error)
	assert.EqualValues(t, 1, count)
}
