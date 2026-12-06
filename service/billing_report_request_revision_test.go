package service

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScheduledBillingReportSameSecondRequestTakeover(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := setupVersionServiceTestDB(t)
		require.NoError(t, db.AutoMigrate(&model.TaskBillingDelivery{}, &model.SystemTask{}, &model.SystemTaskLock{}))
		prepareDailyReportExportTest(t)
		ctx := model.WithLowPriorityDailyReport(t.Context())
		now := time.Now().In(model.UsageAnalyticsZone())
		yesterday := time.Date(now.Year(), now.Month(), now.Day()-1, 0, 0, 0, 0, now.Location())
		start := yesterday.Unix()
		date := yesterday.Format(time.DateOnly)
		require.NoError(t, db.Create(&model.User{Id: 7, Username: "revision-fixture"}).Error)
		logs := make([]model.Log, 61)
		for i := range logs {
			logs[i] = model.Log{UserId: 7, ModelName: "text", Type: model.LogTypeConsume, CreatedAt: start + 1 + int64(i), Quota: 10}
		}
		require.NoError(t, db.Create(&logs).Error)
		require.NoError(t, model.RequestBillingReportRebuild(ctx, date))
		var revision int64
		require.NoError(t, db.Table("billing_report_rebuilds").Select("requested_at").Where("start = ?", start).Scan(&revision).Error)
		var draft string
		task := &model.SystemTask{TaskID: "export-fixture"}
		for _, runner := range []string{"runner", "takeover", "publish"} {
			require.NoError(t, db.Model(&model.SystemTaskLock{}).Where("type = ?", model.UsageReportTaskType).Update("locked_by", runner).Error)
			// Move the scheduler's selection clock past its cooldown while keeping
			// the request and candidate creation on the same deterministic second.
			gate := func(ctx context.Context) error {
				var complete int64
				require.NoError(t, db.Table("daily_report_stages").Where("start = ? AND copying_generation = ''", start).Count(&complete).Error)
				if runner != "publish" && complete == 2 {
					return model.ErrDailyReportResourcePressure
				}
				return ctx.Err()
			}
			require.NoError(t, runDailyReportAt(ctx, task, runner, gate, now.Add(2*time.Minute)))
			if runner != "publish" {
				var stage struct {
					Generation      string
					AsOf            int64
					RequestRevision *int64
				}
				require.NoError(t, db.Table("daily_report_stages").Where("start = ? AND kind = ?", start, model.DailyReportBilling).Take(&stage).Error)
				require.NotNil(t, stage.RequestRevision)
				require.Equal(t, revision, *stage.RequestRevision)
				require.Equal(t, revision/int64(time.Second), stage.AsOf)
				if draft == "" {
					draft = stage.Generation
				}
				require.Equal(t, draft, stage.Generation)
			}
		}
		bound, report, err := model.ResolveBillingReport(ctx, start, start+86399, "")
		require.NoError(t, err)
		require.Equal(t, draft, report.Version)
		summary, err := model.GetBillingCustomerStatement(bound, 7, start, start+86399, "api_key", 0, "", "")
		require.NoError(t, err)
		assert.EqualValues(t, 610, summary.Summary.NetQuota)
		var inserted int64
		require.NoError(t, db.Table("billing_report_lines").Count(&inserted).Error)
		assert.EqualValues(t, 61, inserted)
		require.NoError(t, db.Create(&model.Log{UserId: 7, ModelName: "text", Type: model.LogTypeConsume, CreatedAt: start + 62, Quota: 7}).Error)
		require.NoError(t, model.RequestBillingReportRebuild(ctx, date))
		require.NoError(t, runDailyReportAt(ctx, task, "publish", context.Context.Err, now.Add(2*time.Minute)))
		bound, report, err = model.ResolveBillingReport(ctx, start, start+86399, "")
		require.NoError(t, err)
		require.NotEqual(t, draft, report.Version)
		require.NoError(t, db.Table("billing_report_lines").Where("generation = ?", report.Version).Distinct("source_id").Count(&inserted).Error)
		assert.EqualValues(t, 62, inserted)
		summary, err = model.GetBillingCustomerStatement(bound, 7, start, start+86399, "api_key", 0, "", "")
		require.NoError(t, err)
		assert.EqualValues(t, 617, summary.Summary.NetQuota)
		var pending int64
		require.NoError(t, db.Table("billing_report_rebuilds").Where("start = ?", start).Count(&pending).Error)
		assert.Zero(t, pending)
		require.NoError(t, runDailyReportAt(ctx, task, "publish", context.Context.Err, now.Add(2*time.Minute)))
		var generations int64
		require.NoError(t, db.Table("billing_report_generations").Where("start = ?", start).Count(&generations).Error)
		assert.EqualValues(t, 2, generations)
	})
}
