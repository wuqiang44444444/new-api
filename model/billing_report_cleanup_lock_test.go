package model

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Hold the selected detail lock across deletion. A SQL timeout must end the
// whole batch, release its connection, and leave zero charged progress.
func TestPostgresBillingReportPruneLockTimeout(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	if db.Dialector.Name() != "postgres" {
		t.Skip("requires the isolated PostgreSQL lock manager")
	}
	require.NoError(t, db.AutoMigrate(&CustomerExportJob{}))
	now := time.Now().Unix()
	const id = "blocked-detail"
	require.NoError(t, db.Create(&billingReportGeneration{ID: id, Start: start, CreatedAt: now - 7200}).Error)
	require.NoError(t, db.Create(&billingReportLine{Generation: id, SourceID: 1}).Error)
	var committed int64
	ctx := WithBillingReportCleanupBudget(t.Context(), 500, func(batch BillingReportCleanupBatch) { committed += batch.Rows })
	holder := db.Begin()
	require.NoError(t, holder.Error)
	defer holder.Rollback()
	require.NoError(t, lockForUpdate(holder).Where("generation = ?", id).Take(&billingReportLine{}).Error)
	blocked := make(chan error, 1)
	go func() { _, err := PruneBillingReportGenerations(ctx, now); blocked <- err }()
	var waiting bool
	require.Eventually(t, func() bool {
		return db.Raw("SELECT EXISTS (SELECT FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock' AND query ILIKE 'DELETE%billing_report_lines%')").Scan(&waiting).Error == nil && waiting
	}, 2*time.Second, 10*time.Millisecond)
	sample, err := DailyReportDatabaseSampler(ctx)
	require.NoError(t, err)
	loads, err := sample(ctx)
	require.NoError(t, err)
	require.Positive(t, loads[0].LockWaiters)
	err = <-blocked
	require.Error(t, err)
	var stillHeld int64
	require.NoError(t, db.Model(&billingReportLine{}).Where("generation = ?", id).Count(&stillHeld).Error)
	assert.EqualValues(t, 1, stillHeld)
	assert.Zero(t, committed)
	require.NoError(t, holder.Rollback().Error)
	pruned, err := PruneBillingReportGenerations(ctx, now)
	require.NoError(t, err)
	assert.True(t, pruned)
	assert.EqualValues(t, 1, committed)
}

func TestDailyReportAmbiguousPublishReadsBackCommit(t *testing.T) {
	db, start, end := setupBillingReportTest(t)
	ctx := StageDailyReport(t.Context())
	require.NoError(t, db.Create(&Log{UserId: 7, Type: LogTypeConsume, CreatedAt: start + 1, Quota: 10}).Error)
	require.NoError(t, BuildBillingReportDay(ctx, start, "billing-test", "runner", nil, nil))
	lost := errors.New("publication acknowledgement lost")
	ctx = WithDailyReportBatchExecutor(ctx, func(ctx context.Context, park bool, run func(context.Context) error) error {
		err := run(ctx)
		if phase, _ := ctx.Value(dailyReportPhaseKey{}).(string); phase == "publication" && err == nil {
			return lost
		}
		return err
	})
	require.NoError(t, PublishScheduledDailyReport(ctx, []DailyReportScope{{Start: start, Kind: DailyReportBilling}}, "billing-test", "runner", start, nil))
	bound, _, err := ResolveBillingReport(ctx, start, end, "")
	require.NoError(t, err)
	statement, err := GetBillingCustomerStatement(bound, 7, start, end, "api_key", 0, "", "")
	require.NoError(t, err)
	assert.EqualValues(t, 10, statement.Summary.NetQuota)
}

// Exercise both lock orders with independent PostgreSQL sessions. An export
// that wins admission owns its version until completion. A late pin must retry.
func TestPostgresBillingReportExportPublicationBarrier(t *testing.T) {
	db, start, end := setupBillingReportTest(t)
	if db.Dialector.Name() != "postgres" {
		t.Skip("requires PostgreSQL row-lock observation")
	}
	require.NoError(t, db.AutoMigrate(&CustomerExportJob{}))
	ctx := t.Context()
	require.NoError(t, db.Create(&Log{UserId: 7, Type: LogTypeConsume, CreatedAt: start + 1, Quota: 10}).Error)
	require.NoError(t, BuildBillingReportDay(ctx, start, "billing-test", "runner", nil, nil))
	_, old, err := ResolveBillingReport(ctx, start, end, "")
	require.NoError(t, err)
	filters := CustomerExportFilters{BillingReportVersion: old.Version, StartTimestamp: start, EndTimestamp: end + 1}
	require.NoError(t, db.Create(&Log{UserId: 7, Type: LogTypeRefund, CreatedAt: start + 2, Quota: 3}).Error)
	require.NoError(t, BuildBillingReportDay(StageDailyReport(ctx), start, "billing-test", "runner", nil, nil))
	holder := db.Begin()
	require.NoError(t, holder.Error)
	defer holder.Rollback()
	require.NoError(t, pinDailyReportExport(holder, "first", filters))
	require.NoError(t, holder.Create(&CustomerExportJob{JobID: "first", Status: CustomerExportJobStatusQueued}).Error)
	result := make(chan error, 1)
	go func() {
		result <- PublishScheduledDailyReport(ctx, []DailyReportScope{{Start: start, Kind: DailyReportBilling}}, "billing-test", "runner", start, nil)
	}()
	waitForHeadLock := func() {
		t.Helper()
		require.Eventually(t, func() bool {
			var locked bool
			return db.Raw("SELECT EXISTS(SELECT FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock' AND query ILIKE '%billing_report_heads%')").Scan(&locked).Error == nil && locked
		}, 2*time.Second, 10*time.Millisecond)
	}
	waitForHeadLock()
	require.NoError(t, holder.Commit().Error)
	require.NoError(t, <-result)
	bound, _, err := ResolveAcceptedBillingExport(ctx, start, end, old.Version, "first")
	require.NoError(t, err)
	lines, _, err := ReadBillingReportCustomerExportBatch(bound, 7, filters, 0, 10)
	require.NoError(t, err)
	require.Len(t, lines, 1)
	_, current, err := ResolveBillingReport(ctx, start, end, "")
	require.NoError(t, err)
	filters.BillingReportVersion = current.Version
	holder = db.Begin()
	require.NoError(t, holder.Error)
	defer holder.Rollback()
	// Model the pointer write while the publishing transaction owns the head.
	require.NoError(t, holder.Model(&billingReportHead{}).Where("start=?", start).Update("generation", "next-generation").Error)
	go func() {
		result <- db.Transaction(func(tx *gorm.DB) error { return pinDailyReportExport(tx, "late", filters) })
	}()
	waitForHeadLock()
	require.NoError(t, holder.Commit().Error)
	require.ErrorIs(t, <-result, ErrBillingReportChanged)
	var refs int64
	require.NoError(t, db.Model(&dailyReportExportReference{}).Where("job_id=?", "late").Count(&refs).Error)
	assert.Zero(t, refs)
}
