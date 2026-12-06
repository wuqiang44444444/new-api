package service

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func setupDailyReportCoverageRetryDB(t *testing.T) *gorm.DB {
	t.Helper()
	// Integration runs point each subtest at a dedicated, empty database.
	dsn := os.Getenv("TEST_DAILY_REPORT_WORKER_POSTGRES_DSN")
	if dsn == "" {
		return setupVersionServiceTestDB(t)
	}
	db, err := gorm.Open(postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true}), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	previousDB, previousLogs := model.DB, model.LOG_DB
	previousMain, previousLogType := common.MainDatabaseType(), common.LogDatabaseType()
	model.DB, model.LOG_DB = db, db
	common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogs
		common.SetDatabaseTypes(previousMain, previousLogType)
		_ = pool.Close()
	})
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.User{}, &model.Channel{}, &model.Task{}))
	return db
}

func TestDailyReportRetriesCoverageTimeoutAndPublishesBothRefundDates(t *testing.T) {
	for _, tc := range []struct {
		phase     string
		allowPark bool
	}{
		{phase: "candidate_reuse", allowPark: true},
		{phase: "final_coverage", allowPark: false},
	} {
		t.Run(tc.phase, func(t *testing.T) {
			db := setupDailyReportCoverageRetryDB(t)
			require.NoError(t, db.AutoMigrate(&model.TaskBillingDelivery{}, &model.SystemTask{}, &model.SystemTaskLock{}))
			prepareDailyReportExportTest(t)
			ctx := model.WithLowPriorityDailyReport(t.Context())
			coverageLimit := 5 * time.Second
			if db.Dialector.Name() == "postgres" {
				coverageLimit = 3 * time.Second
			}
			task := &model.SystemTask{TaskID: "export-fixture"}
			const runner = "runner"
			now := time.Now().In(model.UsageAnalyticsZone())
			selectionTime := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 1, 0, now.Location())
			completion := selectionTime.AddDate(0, 0, -5).Add(-time.Second)
			refund := selectionTime.AddDate(0, 0, -3).Add(-time.Second)
			upstream := model.Task{TaskID: "coverage-retry-refund", UserId: 7, FinishTime: completion.Unix() + 1, Status: model.TaskStatusSuccess}
			require.NoError(t, db.Create(&upstream).Error)
			require.NoError(t, db.Create(&model.TaskBillingDelivery{
				TaskRowID: upstream.ID, Event: "customer_refund", BeforeQuota: 100, AfterQuota: 70,
				CreatedAt: refund.Unix() + 1, DeliveredAt: now.Unix(),
			}).Error)
			require.NoError(t, db.Create(&[]model.Log{
				{UserId: 7, CreatedAt: completion.Unix() + 1, Type: model.LogTypeConsume, Quota: 100},
				{UserId: 7, CreatedAt: refund.Unix() + 1, Type: model.LogTypeRefund, Quota: 30},
			}).Error)
			require.NoError(t, model.RequestBillingReportRebuild(ctx, refund.Format(time.DateOnly)))
			// Candidates built after the request's timestamp should be reusable.
			require.NoError(t, db.Table("billing_report_rebuilds").Where("start = ?", refund.Unix()).
				Update("requested_at", now.Add(-time.Minute).UnixNano()).Error)
			stageCtx := model.WithDailyReportRebuildRevisions(model.StageDailyReport(ctx), map[int64]model.DailyReportRebuildRevision{refund.Unix(): {RequestedAt: now.Add(-time.Minute).UnixNano()}})
			require.NoError(t, model.BuildBillingReportDay(stageCtx, refund.Unix(), task.TaskID, runner, nil, nil))
			for _, date := range []time.Time{completion, refund} {
				require.NoError(t, model.BuildUsageReportDay(stageCtx, date.Format(time.DateOnly), task.TaskID, runner, nil))
			}
			var candidates []string
			require.NoError(t, db.Table("daily_report_stages").Order("start, kind").Pluck("generation", &candidates).Error)
			require.Len(t, candidates, 3)

			injected := false
			failing := model.WithDailyReportBatchExecutor(ctx, func(ctx context.Context, allowPark bool, run func(context.Context) error) error {
				// PostgreSQL also checks dependencies before final log coverage.
				if !injected && allowPark == tc.allowPark && model.DailyReportBatchLimit(ctx) == coverageLimit {
					injected = true
					expired, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
					defer cancel()
					return run(expired)
				}
				return run(ctx)
			})
			logs := captureDailyReportLogs(t)
			require.ErrorIs(t, runDailyReportAt(failing, task, runner, context.Context.Err, selectionTime), context.DeadlineExceeded)
			require.True(t, injected)
			assert.Contains(t, logs.String(), "task_id=export-fixture phase="+tc.phase+
				" main_date="+refund.Format(time.DateOnly)+" batch_date="+completion.Format(time.DateOnly)+" projections=usage reason=timeout")
			assert.Contains(t, logs.String(), "sql_attempted=true")

			var retained []string
			require.NoError(t, db.Table("daily_report_stages").Order("start, kind").Pluck("generation", &retained).Error)
			assert.Equal(t, candidates, retained)
			for _, table := range []string{"billing_report_heads", "usage_report_days"} {
				var count int64
				require.NoError(t, db.Table(table).Count(&count).Error)
				assert.Zero(t, count)
			}
			var reasons []string
			require.NoError(t, db.Table("daily_report_retries").Pluck("failure_reason", &reasons).Error)
			assert.Equal(t, []string{"timeout", "timeout", "timeout"}, reasons)
			require.NoError(t, db.Table("daily_report_retries").Where("start IN ?", []int64{completion.Unix(), refund.Unix()}).
				Update("retry_at", selectionTime.Unix()-1).Error)

			budget := dailyReportBudget{admission: func(context.Context) reportAdmissionDecision {
				return reportAdmissionDecision{at: time.Now()}
			}}
			retry := model.WithDailyReportBatchExecutor(ctx, budget.execute)
			require.NoError(t, runDailyReportAt(retry, task, runner, context.Context.Err, selectionTime))
			var billing, usage []string
			require.NoError(t, db.Table("billing_report_heads").Pluck("generation", &billing).Error)
			require.NoError(t, db.Table("usage_report_days").Order("start").Pluck("generation", &usage).Error)
			assert.Equal(t, []string{candidates[1]}, billing)
			assert.Equal(t, []string{candidates[0], candidates[2]}, usage)
			var retries int64
			require.NoError(t, db.Table("daily_report_retries").Count(&retries).Error)
			assert.Zero(t, retries)
		})
	}
}
