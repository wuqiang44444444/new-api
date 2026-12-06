package service

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBillingCleanupContinuesImmediatelyAndRechecksDueBills(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := setupVersionServiceTestDB(t)
		require.NoError(t, db.AutoMigrate(&model.SystemTask{}, &model.SystemTaskLock{}, &model.TaskBillingDelivery{}, &model.CustomerExportJob{}))
		prepareDailyReportExportTest(t)
		require.NoError(t, model.ReleaseSystemTaskLock("export-fixture", "runner"))
		pending, err := model.CreateSystemTask(model.UsageReportTaskType, nil, nil)
		require.NoError(t, err)
		claim := func(p *model.SystemTask) *model.SystemTask {
			t.Helper()
			task, ok, err := model.ClaimSystemTask(p.ID, p.Type, "cleanup-runner", time.Now().Add(5*time.Minute).Unix())
			require.NoError(t, err)
			require.True(t, ok)
			return task
		}
		now := time.Now().In(model.UsageAnalyticsZone())
		day := time.Date(now.Year(), now.Month(), now.Day()-1, 0, 0, 0, 0, now.Location())
		require.NoError(t, db.Create(&model.User{Id: 7, Username: "cleanup-continuation"}).Error)
		require.NoError(t, db.Create(&model.Log{UserId: 7, CreatedAt: day.Unix() + 1, Type: model.LogTypeConsume, Quota: 17}).Error)
		require.NoError(t, model.RequestBillingReportRebuild(t.Context(), day.Format(time.DateOnly)))
		require.NoError(t, db.Table("billing_report_generations").Create(map[string]any{"id": "unused", "published": false, "created_at": now.Unix()}).Error)
		for i := 1; i <= 5; i++ {
			require.NoError(t, db.Table("billing_report_lines").Create(map[string]any{"generation": "unused", "source_id": i}).Error)
		}
		work := model.WithBillingReportCleanupBudget(model.WithLowPriorityDailyReport(t.Context()), 1, nil)
		b := dailyReportBudget{admission: func(context.Context) reportAdmissionDecision {
			return reportAdmissionDecision{idle: true, at: time.Now(), localCompleted: common.CurrentReportForeground().Operations[common.ReportForegroundRequest].Completed}
		}}
		slowCleanup := func(ctx context.Context) error {
			if billing, _ := ctx.Value(billingReportCleanupWorkKey{}).(bool); billing {
				return waitDailyReportBudget(ctx, 21*time.Second)
			}
			return ctx.Err()
		}
		task := claim(pending)
		full, err := runScheduledDailyReportPass(work, task, "cleanup-runner", slowCleanup)
		require.NoError(t, err)
		require.True(t, full)
		var remaining int64
		require.NoError(t, db.Table("billing_report_lines").Where("generation = ?", "unused").Count(&remaining).Error)
		require.EqualValues(t, 3, remaining)
		checkBill := func(net int64) {
			t.Helper()
			ctx, m, err := model.ResolveBillingReport(t.Context(), day.Unix(), day.Unix()+86399, "")
			require.NoError(t, err)
			require.Equal(t, 1, m.PublishedDays)
			statement, err := model.GetBillingCustomerStatement(ctx, 7, day.Unix(), day.Unix()+86399, "api_key", 0, "", "")
			require.NoError(t, err)
			assert.EqualValues(t, net, statement.Summary.NetQuota)
		}
		checkBill(17)
		require.ErrorIs(t, b.finishBillingReportPass(work, task, "stale-owner", full), model.ErrSystemTaskLockLost)
		active, err := model.GetActiveSystemTask(task.Type)
		require.NoError(t, err)
		require.NotNil(t, active)
		require.Equal(t, task.ID, active.ID)
		require.NoError(t, b.finishBillingReportPass(work, task, "cleanup-runner", full))
		next, err := model.GetActiveSystemTask(task.Type)
		require.NoError(t, err)
		require.NotNil(t, next)
		require.NotEqual(t, task.ID, next.ID)
		require.Equal(t, time.Now().Unix(), next.CreatedAt)
		require.NoError(t, db.Create(&model.Log{UserId: 7, CreatedAt: day.Unix() + 2, Type: model.LogTypeRefund, Quota: 3}).Error)
		require.NoError(t, model.RequestBillingReportRebuild(t.Context(), day.Format(time.DateOnly)))
		next = claim(next)
		full, err = runScheduledDailyReportPass(work, next, "cleanup-runner", context.Context.Err)
		require.NoError(t, err)
		require.False(t, full)
		checkBill(14)
		require.NoError(t, db.Table("billing_report_lines").Where("generation = ?", "unused").Count(&remaining).Error)
		require.Zero(t, remaining)
		require.NoError(t, b.finishBillingReportPass(work, next, "cleanup-runner", full))
		active, err = model.GetActiveSystemTask(task.Type)
		require.NoError(t, err)
		assert.Nil(t, active)
	})
}

func TestBillingCleanupOnlyContinuesOnIdleHealthyAdmission(t *testing.T) {
	snapshot := common.CurrentReportForeground()
	for _, tc := range []struct {
		name string
		d    reportAdmissionDecision
		want bool
	}{
		{"idle", reportAdmissionDecision{idle: true}, true},
		{"quiet baseline", reportAdmissionDecision{idle: true, pressure: reportPause, quietBaselineOnly: true}, true},
		{"ongoing requests", reportAdmissionDecision{}, false},
		{"lock contention", reportAdmissionDecision{idle: true, pressure: reportReduce}, false},
		{"missing telemetry", reportAdmissionDecision{idle: true, pressure: reportPause}, false},
		{"burst", reportAdmissionDecision{idle: true, cleanupBurst: true}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.d.localCompleted = snapshot.Operations[common.ReportForegroundRequest].Completed
			b := dailyReportBudget{admission: func(context.Context) reportAdmissionDecision { return tc.d }}
			assert.Equal(t, tc.want, b.canContinueBillingCleanup(t.Context()))
		})
	}
	sample := reportAdmissionDecision{idle: true, localCompleted: snapshot.Operations[common.ReportForegroundRequest].Completed}
	b := dailyReportBudget{admission: func(context.Context) reportAdmissionDecision { return sample }}
	request := common.BeginReportForeground(common.ReportForegroundRequest)
	inFlight := b.canContinueBillingCleanup(t.Context())
	request.Finish(false)
	assert.False(t, inFlight)
	assert.False(t, b.canContinueBillingCleanup(t.Context()))
}
