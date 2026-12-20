package model

import (
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCustomerStatementPublicationSerializesWithWithdrawal(t *testing.T) {
	if os.Getenv("TEST_CONSUMPTION_CONCURRENCY_DSN") == "" {
		t.Skip("requires a disposable PostgreSQL database")
	}
	ctx, db, reader, worker, day := consumptionReaderFixture(t, "parallel")
	require.Equal(t, "postgres", db.Dialector.Name())
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(4)
	publishConsumptionDay(t, ctx, worker, day)
	require.NoError(t, db.Migrator().CreateTable(&CustomerExportJob{}, &CustomerExportSlot{}))
	require.NoError(t, db.Create(&CustomerExportSlot{ID: 1}).Error)
	old := DB
	DB = db
	t.Cleanup(func() { DB = old })

	filter := ConsumptionFilter{View: "self", UserID: 7, Start: day.day, End: day.day + 86400, Group: "detail"}
	selection, err := reader.Select(ctx, 7, filter, day.day+100000)
	require.NoError(t, err)
	require.Len(t, selection.Pins, 1)
	job, created, err := CreateCustomerExportJob(7, 7, CustomerExportJobTypeConsumption, CustomerExportFilters{
		Consumption: &selection, FieldVersion: CustomerStatementFieldVersion, Statement: &CustomerStatementOptions{},
	})
	require.NoError(t, err)
	require.True(t, created)
	claimed, err := ClaimConsumptionExport("statement-worker", common.GetTimestamp(), 60)
	require.NoError(t, err)
	require.NotNil(t, claimed)

	withdraw := db.Begin()
	require.NoError(t, withdraw.Error)
	defer withdraw.Rollback()
	require.NoError(t, withdraw.Model(&consumptionDay{}).Where("day = ?", day.day).Update("published_at", 0).Error)
	finished := make(chan error, 1)
	go func() {
		finished <- FinishCustomerStatementExport(claimed, "statement-worker", &CustomerExportArtifact{ExpiresAt: common.GetTimestamp() + 3600}, &selection)
	}()
	require.Eventually(t, func() bool {
		var waiting bool
		err := db.Raw(`SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE pid <> pg_backend_pid() AND query LIKE '%consumption_days%FOR UPDATE%' AND wait_event_type='Lock')`).Scan(&waiting).Error
		return err == nil && waiting
	}, 2*time.Second, 10*time.Millisecond, "the publish transaction should wait on the report day")
	require.NoError(t, withdraw.Commit().Error)
	select {
	case err := <-finished:
		require.ErrorIs(t, err, ErrConsumptionChanged)
	case <-time.After(6 * time.Second):
		t.Fatal("publication did not end after report withdrawal")
	}
	current, err := GetCustomerExportJob(job.JobID)
	require.NoError(t, err)
	assert.Equal(t, CustomerExportJobStatusRunning, current.Status)
	assert.Nil(t, current.ToView().Artifact)
}
