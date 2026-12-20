package model

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConsumptionBatchPendingSettlement(t *testing.T) {
	ctx, db, _, s := consumptionDayFixture(t, "parallel")
	require.NoError(t, db.Migrator().CreateTable(&Setup{}, &UpstreamUsageReceipt{}, &UpstreamUsageBinding{}))
	day := s.day
	require.NoError(t, db.Create(&Setup{InitializedAt: day + 1}).Error)
	job := BatchJob{Id: "batch", UserId: 8, AppID: 3, ChannelId: 2, PublicModel: "batch", CreatedAt: day + 10, CancelledAt: day + 3600, UpstreamStatus: "cancelled", CountCompleted: 2, LineCount: 3, SettleState: BatchSettleDebt, TargetQuota: common.GetPointer(100)}
	require.NoError(t, db.Create(&job).Error)
	lines := []BatchJobLine{{Id: 1, JobId: job.Id, CustomId: "a", Status: "completed", InputTokens: 60, FinalQuota: 30}, {Id: 2, JobId: job.Id, CustomId: "b", Status: "completed", InputTokens: 200, FinalQuota: 70}}
	bad := job
	bad.Id, bad.UserId, bad.CountCompleted, bad.TargetQuota = "bad", 9, 1, common.GetPointer(30)
	require.NoError(t, db.Create(&bad).Error)
	lines = append(lines, BatchJobLine{Id: 3, JobId: bad.Id, CustomId: "bad", Status: "completed", InputTokens: 60, FinalQuota: 30})
	require.NoError(t, db.Create(&lines).Error)
	now := day + 86400 + dailyReportCloseDelay
	run := func() error { return RunConsumptionPass(ctx, UsageReportTaskType, "owner", now, 0) }
	require.NoError(t, run())
	var pending int64
	require.NoError(t, db.Model(&consumptionOpen{}).Where("user_id=8").Count(&pending).Error)
	require.EqualValues(t, 2, pending)
	require.NoError(t, db.Model(&BatchJob{}).Where("id=?", job.Id).Update("settle_state", BatchSettleSettled).Error)
	require.NoError(t, db.Model(&BatchJob{}).Where("id=?", bad.Id).Updates(map[string]any{"settle_state": BatchSettleSettled, "target_quota": 31}).Error)
	for range 2 {
		err := run()
		var after consumptionDaily
		require.NoError(t, db.Where("user_id=8").Take(&after).Error)
		var count int64
		require.NoError(t, db.Model(&consumptionOpen{}).Where("source_id IN ?", []int{1, 2}).Count(&count).Error)
		require.NoError(t, err)
		assert.Zero(t, after.MissingAmount)
		assert.Equal(t, testQuota(100), after.FinalQuota)
		assert.Zero(t, after.MissingOriginal)
		assert.Equal(t, testQuota(100), after.OriginalQuota)
		assert.Zero(t, count)
		assert.Zero(t, after.Pending)
		var other consumptionDaily
		require.NoError(t, db.Where("user_id=9").Take(&other).Error)
		assert.Zero(t, other.MissingAmount)
		assert.Equal(t, testQuota(30), other.FinalQuota)
		assert.Zero(t, other.Pending)
	}
}

func TestConsumptionReservationVisible(t *testing.T) {
	ctx, db, r, _, s := consumptionReaderFixture(t, "parallel")
	day := s.day
	require.NoError(t, db.Create(&BillingStatementRetention{PeriodStart: naturalMonthStartAt(day), Status: BillingStatementRetentionComplete}).Error)
	require.NoError(t, db.Migrator().CreateTable(&Setup{}, &UpstreamUsageReceipt{}, &UpstreamUsageBinding{}))
	require.NoError(t, db.Create(&Setup{InitializedAt: day + 1}).Error)
	b := &TaskBillingContext{TieredSnapshot: &billingexpr.BillingSnapshot{ExprString: "tier(\"request\", fixed(0.02))", ExprVersion: 1, GroupRatio: 1, QuotaPerUnit: 500000}}
	task := Task{ID: 70, UserId: 8, AppID: 9, ChannelId: 1, TaskID: "reserved", Properties: Properties{OriginModelName: "model"}, FinishTime: day + 1, Status: TaskStatusSuccess, BillingState: TaskBillingStateDebt, PrivateData: TaskPrivateData{BillingContext: b}}
	require.NoError(t, db.Create(&task).Error)
	now := day + 86400 + dailyReportCloseDelay
	require.NoError(t, RunConsumptionPass(ctx, UsageReportTaskType, "owner", now, 0))
	var n int64
	require.NoError(t, db.Model(&consumptionOpen{}).Where("user_id=8 AND app_id=9").Count(&n).Error)
	require.EqualValues(t, 1, n)
	for _, user := range []int{7, 8} {
		for _, group := range []string{"day", "total"} {
			f := ConsumptionFilter{View: "self", Start: day, End: day + 86400, Group: group}
			set, err := r.Select(ctx, user, f, now)
			require.NoError(t, err)
			page, _, err := r.Read(ctx, user, set, ConsumptionCursor{}, 1, &ConsumptionNames{})
			require.NoError(t, err)
			require.Len(t, page.Calendar, 1)
			if user == 8 {
				assert.Empty(t, page.Rows)
				assert.EqualValues(t, 1, page.Calendar[0].Unassigned)
				assert.False(t, page.Calendar[0].Gap)
				f.AppID = 10
				scoped, err := r.Select(ctx, user, f, now)
				require.NoError(t, err)
				assert.False(t, scoped.Calendar[0].Gap)
				assert.Zero(t, scoped.Calendar[0].Unassigned)
			} else {
				require.Len(t, page.Rows, 1)
				assert.Equal(t, testQuota(0), page.Rows[0].Charge.FinalQuota)
				assert.False(t, page.Calendar[0].Gap)
			}
		}
	}
}
func TestCustomerExportArchivedLogs(t *testing.T) {
	ctx, db, _, _ := consumptionDayFixture(t, "parallel")
	if db.Dialector.Name() != "postgres" {
		t.Skip("requires isolated PostgreSQL and SQLite archive")
	}
	month := naturalMonthStartAt(time.Now().AddDate(-1, 0, 0).Unix())
	path := filepath.Join(t.TempDir(), "history.sqlite")
	t.Setenv("MONTH_ARCHIVE_PATH", path)
	var receipt ArchiveReceipt
	t.Run("source", func(t *testing.T) {
		sourceCtx, source, _, _ := consumptionDayFixture(t, "sqlite")
		require.NoError(t, source.Create(&Log{Id: 500, CreatedAt: month + 1, RequestId: "example-one", Type: LogTypeConsume, ChannelId: 2, UserId: 7, Quota: 40}).Error)
		var err error
		receipt, err = stageArchiveMonth(sourceCtx, source, path, monthArchiveRoute{ArchiveReceipt: ArchiveReceipt{Month: month, Dataset: "logs"}})
		require.NoError(t, err)
	})
	t.Cleanup(func() { archiveChecks.Delete(path + "|" + receipt.Digest) })
	require.NoError(t, db.Migrator().CreateTable(&monthArchiveRoute{}))
	require.ErrorIs(t, checkLogArchiveCatalog(db.WithContext(ctx), path), errArchiveIntegrity)
	require.ErrorIs(t, advanceArchiveMonth(ctx, db, path, month, "logs"), errArchiveIntegrity)
	require.NoError(t, db.Create(&monthArchiveRoute{ArchiveReceipt: receipt, State: "detached"}).Error)
	require.NoError(t, checkLogArchiveCatalog(db.WithContext(ctx), path))
	require.NoError(t, db.Create(&Log{Id: 499, CreatedAt: month + 10, RequestId: "example-two", Type: LogTypeConsume, ChannelId: 2, UserId: 7, Quota: 7}).Error)
	before, prev, prevKind, prevGroup := DB, LOG_DB, common.LogDatabaseType(), logGroupCol
	t.Cleanup(func() {
		DB, LOG_DB = before, prev
		common.SetDatabaseTypes(common.MainDatabaseType(), prevKind)
		logGroupCol = prevGroup
	})
	DB, LOG_DB = db, db
	common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)
	logGroupCol = "\"group\""
	n, amt := 0, 0
	require.NoError(t, StreamUserLogs(ctx, 7, LogFilter{StartTimestamp: month, EndTimestamp: month + 86399}, func(l *Log) error { n++; amt += l.Quota; return nil }))
	upper, err := CustomerExportLogUpperBound(ctx, CustomerExportBatchParams{UserId: 7, StartTimestamp: month, EndTimestamp: month + 86400})
	require.NoError(t, err)
	require.EqualValues(t, 500, upper)
	params := CustomerExportBatchParams{UserId: 7, StartTimestamp: month, EndTimestamp: month + 86400, UpperId: upper, Limit: 1}
	var async int
	var ids []int
	for _, want := range []int{499, 500} {
		rows, err := NextCustomerExportLogBatch(ctx, params)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, want, rows[0].Id)
		async += rows[0].Quota
		ids = append(ids, rows[0].Id)
		params.CursorId = int64(rows[0].Id)
	}
	rows, err := NextCustomerExportLogBatch(ctx, params)
	require.NoError(t, err)
	assert.Empty(t, rows)
	assert.Equal(t, 47, amt)
	assert.Equal(t, 2, n)
	assert.Equal(t, n, len(ids))
	assert.Equal(t, amt, async)

	require.NoError(t, db.Model(&Log{}).Where("id=?", 499).Updates(map[string]any{"quota": nil, "prompt_tokens": nil, "completion_tokens": nil}).Error)
	mixed, err := readConsumptionLogPage(ctx, db, month, month+86400, logPageCursor{}, 10)
	require.NoError(t, err)
	require.Len(t, mixed, 2)
	assert.Equal(t, 499, mixed[0].Id)
	assert.True(t, mixed[0].QuotaMissing)
	assert.True(t, mixed[0].PromptMissing)
	assert.True(t, mixed[0].CompletionMissing)
	assert.Equal(t, 500, mixed[1].Id)
	assert.False(t, mixed[1].CompletionMissing)
	assert.Zero(t, mixed[1].CompletionTokens)
}
