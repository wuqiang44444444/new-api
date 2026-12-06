package model

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestBillingReportRetirementProtectsAcceptedExport(t *testing.T) {
	db, start, end := setupBillingReportTest(t)
	require.NoError(t, db.AutoMigrate(&CustomerExportJob{}))
	ctx := t.Context()
	require.NoError(t, db.Create(&Log{UserId: 7, Type: LogTypeConsume, CreatedAt: start + 1, Quota: 10}).Error)
	require.NoError(t, BuildBillingReportDay(ctx, start, "billing-test", "runner", nil, nil))
	reader, old, err := ResolveBillingReport(ctx, start, end, "")
	require.NoError(t, err)
	filters := CustomerExportFilters{BillingReportVersion: old.Version, StartTimestamp: start, EndTimestamp: end + 1}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		if err := pinDailyReportExport(tx, "accepted", filters); err != nil {
			return err
		}
		return tx.Create(&CustomerExportJob{JobID: "accepted", Status: CustomerExportJobStatusQueued}).Error
	}))
	require.NoError(t, db.Create(&Log{UserId: 7, Type: LogTypeRefund, CreatedAt: start + 2, Quota: 3}).Error)
	require.NoError(t, BuildBillingReportDay(ctx, start, "billing-test", "runner", nil, nil))
	_, _, err = ResolveBillingReport(ctx, start, end, old.Version)
	require.ErrorIs(t, err, ErrBillingReportChanged)
	require.ErrorIs(t, db.Transaction(func(tx *gorm.DB) error { return pinDailyReportExport(tx, "late", filters) }), ErrBillingReportChanged)
	now := time.Now().Unix() + 2
	var deleted int64
	fast := WithBillingReportCleanupBudget(ctx, 500, func(batch BillingReportCleanupBatch) { deleted += batch.Rows })
	for _, status := range []CustomerExportJobStatus{CustomerExportJobStatusQueued, CustomerExportJobStatusRunning, CustomerExportJobStatusCancelWait} {
		require.NoError(t, db.Model(&CustomerExportJob{}).Where("job_id = ?", "accepted").Update("status", status).Error)
		pruned, err := PruneBillingReportGenerations(fast, now)
		require.NoError(t, err)
		require.False(t, pruned)
		bound, _, err := ResolveAcceptedBillingExport(ctx, start, end, old.Version, "accepted")
		require.NoError(t, err)
		lines, _, err := ReadBillingReportCustomerExportBatch(bound, 7, filters, 0, 10)
		require.NoError(t, err)
		require.Len(t, lines, 1)
		assert.EqualValues(t, 10, lines[0].Quota)
	}
	require.NoError(t, db.Model(&CustomerExportJob{}).Where("job_id = ?", "accepted").Update("status", CustomerExportJobStatusSucceeded).Error)
	_, _, err = ResolveAcceptedBillingExport(ctx, start, end, old.Version, "accepted")
	require.Error(t, err)
	pruned, err := PruneBillingReportGenerations(ctx, now)
	require.NoError(t, err)
	require.True(t, pruned)
	lines, _, err := ReadBillingReportCustomerExportBatch(reader, 7, filters, 0, 10)
	require.NoError(t, err)
	require.Len(t, lines, 1, "a request admitted before the switch completes during the read grace")
	pruned, err = PruneBillingReportGenerations(fast, now+61)
	require.NoError(t, err)
	require.True(t, pruned)
	assert.EqualValues(t, 1, deleted)
	current, _, err := ResolveBillingReport(ctx, start, end, "")
	require.NoError(t, err)
	statement, err := GetBillingCustomerStatement(current, 7, start, end, "api_key", 0, "", "")
	require.NoError(t, err)
	assert.EqualValues(t, 7, statement.Summary.NetQuota)
}

func TestBillingReportComparisonCheckpointSurvivesTakeover(t *testing.T) {
	db, start, end := setupBillingReportTest(t)
	ctx := WithLowPriorityDailyReport(t.Context())
	entries := make([]Log, 139)
	for i := range entries {
		entries[i] = Log{UserId: 7, Type: LogTypeConsume, CreatedAt: start + 1 + int64(i), Quota: 10}
	}
	require.NoError(t, db.CreateInBatches(&entries, 25).Error)
	const task = "billing-test"
	require.NoError(t, BuildBillingReportDay(ctx, start, task, "runner", nil, nil))
	const revision int64 = 1796462345123456789
	revisions := map[int64]DailyReportRebuildRevision{start: {RequestedAt: revision}}
	staged := StageDailyReport(WithDailyReportRebuildRevisions(ctx, revisions))
	require.NoError(t, BuildBillingReportDay(staged, start, task, "runner", nil, nil))
	scope := []DailyReportScope{{Start: start, Kind: DailyReportBilling}}
	var progress dailyReportStage
	interrupted := WithDailyReportWorkerBudget(staged, func(ctx context.Context) error {
		err := db.Where("start = ? AND kind = ?", start, DailyReportBilling).Take(&progress).Error
		if err == nil && progress.ComparisonRows > 0 {
			return ErrDailyReportResourcePressure
		}
		return err
	}, nil)
	require.ErrorIs(t, PublishScheduledDailyReport(interrupted, scope, task, "runner", start, revisions), ErrDailyReportResourcePressure)
	require.EqualValues(t, 128, progress.ComparisonRows)
	require.NoError(t, db.Model(&SystemTaskLock{}).Where("type = ?", UsageReportTaskType).Update("locked_by", "next").Error)
	require.ErrorIs(t, PublishScheduledDailyReport(ctx, scope, task, "runner", start, revisions), ErrSystemTaskLockLost)
	require.NoError(t, PublishScheduledDailyReport(ctx, scope, task, "next", start, revisions))
	bound, published, err := ResolveBillingReport(ctx, start, end, "")
	require.NoError(t, err)
	assert.Equal(t, progress.Generation, published.Version)
	statement, err := GetBillingCustomerStatement(bound, 7, start, end, "api_key", 0, "", "")
	require.NoError(t, err)
	assert.EqualValues(t, 1390, statement.Summary.NetQuota)
}

func TestDailyReportStageMigrationDoesNotClaimLegacyCandidate(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	ctx := StageDailyReport(t.Context())
	scope := DailyReportScope{Start: start, Kind: DailyReportBilling}
	// Simulate the last release: its dated candidate predates both columns.
	require.NoError(t, BuildBillingReportDay(ctx, start, "billing-test", "runner", nil, nil))
	require.NoError(t, db.Exec("ALTER TABLE daily_report_stages DROP COLUMN request_revision").Error)
	require.NoError(t, db.Exec("ALTER TABLE daily_report_stages DROP COLUMN request_generation").Error)
	require.NoError(t, MigrateDailyReports(db))
	var legacy dailyReportStage
	require.NoError(t, db.Where("start = ? AND kind = ?", start, scope.Kind).Take(&legacy).Error)
	assert.Nil(t, legacy.RequestRevision)
	assert.Nil(t, legacy.RequestGeneration)
	ready, err := GetDailyReportStage(ctx, scope, 0)
	require.NoError(t, err)
	require.False(t, ready)
	const rev int64 = 1796462345123456789
	selected := WithDailyReportRebuildRevisions(ctx, map[int64]DailyReportRebuildRevision{start: {RequestedAt: rev}})
	require.NoError(t, BuildBillingReportDay(selected, start, "billing-test", "runner", nil, nil))
	ready, err = GetDailyReportStage(ctx, scope, rev)
	require.NoError(t, err)
	require.True(t, ready)
	require.NoError(t, db.Model(&dailyReportStage{}).Where("start = ?", start).Update("request_generation", legacy.Generation).Error)
	ready, err = GetDailyReportStage(ctx, scope, rev)
	require.NoError(t, err)
	assert.False(t, ready)
}

func TestBillingReportExportRequiresCompleteCurrentDateMap(t *testing.T) {
	db, start, end := setupBillingReportTest(t)
	require.NoError(t, db.AutoMigrate(&CustomerExportJob{}))
	ctx := t.Context()
	end = start + billingReportDaySeconds - 1
	previousDay := start - billingReportDaySeconds
	require.NoError(t, BuildBillingReportDay(ctx, previousDay, "billing-test", "runner", nil, nil))
	_, previous, err := ResolveBillingReport(ctx, previousDay, end, "")
	require.NoError(t, err)
	filters := CustomerExportFilters{StartTimestamp: previousDay, EndTimestamp: end + 1, BillingReportVersion: previous.Version}
	require.NoError(t, BuildBillingReportDay(ctx, start, "billing-test", "runner", nil, nil))
	_, _, err = ResolveBillingReport(ctx, previousDay, end, previous.Version)
	require.ErrorIs(t, err, ErrBillingReportChanged)
	require.ErrorIs(t, db.Transaction(func(tx *gorm.DB) error { return pinDailyReportExport(tx, "partial", filters) }), ErrBillingReportChanged)
	filters.BillingReportVersion = "-"
	require.ErrorIs(t, db.Transaction(func(tx *gorm.DB) error { return pinDailyReportExport(tx, "empty", filters) }), ErrBillingReportChanged)
}

func TestBillingCleanupReclaimsFreshOrphanAndKeepsReferencedCheckpoint(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	require.NoError(t, db.AutoMigrate(&CustomerExportJob{}))
	now := time.Now().Unix()
	checkpoint := billingReportGeneration{ID: "active-checkpoint", Start: start, CreatedAt: now - 12*billingReportDaySeconds}
	orphan := billingReportGeneration{ID: "unused-draft", Start: start, CreatedAt: now}
	require.NoError(t, db.Create([]*billingReportGeneration{&checkpoint, &orphan}).Error)
	require.NoError(t, db.Model(&orphan).Updates(map[string]any{"published": nil, "retired_at": nil}).Error)
	require.NoError(t, db.Create(&dailyReportStage{Start: start, Kind: DailyReportBilling, Generation: checkpoint.ID, AsOf: checkpoint.CreatedAt}).Error)
	require.NoError(t, db.Create([]billingReportLine{{Generation: checkpoint.ID, SourceID: 1}, {Generation: orphan.ID, SourceID: 1}}).Error)
	for i := 0; i < 2; i++ {
		progress, err := PruneBillingReportGenerations(t.Context(), now)
		require.NoError(t, err)
		require.True(t, progress)
	}
	progress, err := PruneBillingReportGenerations(t.Context(), now)
	require.NoError(t, err)
	require.False(t, progress)
	var rows []billingReportLine
	require.NoError(t, db.Find(&rows).Error)
	require.Len(t, rows, 1)
	assert.Equal(t, checkpoint.ID, rows[0].Generation)
	var generations []billingReportGeneration
	require.NoError(t, db.Find(&generations).Error)
	require.Len(t, generations, 1)
	assert.Equal(t, checkpoint.ID, generations[0].ID)
}

func TestBillingCleanupLosingLeaseDuringPacingPreservesAllParts(t *testing.T) {
	for _, part := range []string{"detail", "summary", "payload", "generation"} {
		t.Run(part, func(t *testing.T) {
			db, start, _ := setupBillingReportTest(t)
			require.NoError(t, db.AutoMigrate(&CustomerExportJob{}))
			now := time.Now().Unix()
			gen := billingReportGeneration{ID: "old", Start: start}
			require.NoError(t, db.Create(&gen).Error)
			var row any
			switch part {
			case "detail":
				row = &billingReportLine{Generation: gen.ID, SourceID: 1}
			case "summary":
				row = &billingReportCustomerDay{Generation: gen.ID, UserID: 1}
			case "payload":
				row = &dailyReportPayloadPart{Generation: gen.ID, Kind: reportBillingCustomerPayload, ScopeID: 1, Payload: "{}"}
			default:
				row = &dailyReportExportReference{Generation: gen.ID, JobID: "finished"}
			}
			require.NoError(t, db.Create(row).Error)
			lease := SystemTaskLock{Type: UsageReportTaskType, TaskID: "cleanup", LockedBy: "first", LockedUntil: now + 120}
			require.NoError(t, db.Save(&lease).Error)
			ctx := WithDailyReportRunObservation(t.Context(), lease.TaskID, lease.LockedBy, 0)
			ctx = WithDailyReportWorkerBudget(ctx, func(context.Context) error { return nil }, func(context.Context, int) error {
				return db.Model(&SystemTaskLock{}).Where("type = ? AND task_id = ?", lease.Type, lease.TaskID).Update("locked_by", "second").Error
			})
			pruned, err := PruneBillingReportGenerations(ctx, now)
			require.NoError(t, err)
			assert.False(t, pruned)
			var count int64
			require.NoError(t, db.Model(row).Count(&count).Error)
			assert.EqualValues(t, 1, count)
			require.NoError(t, db.Model(&gen).Count(&count).Error)
			assert.EqualValues(t, 1, count)
		})
	}
}
