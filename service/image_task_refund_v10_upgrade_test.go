package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestImageFullRefundV10UpgradePreservesOtherUnknownCalls(t *testing.T) {
	for _, tc := range []struct {
		name         string
		priorVersion int
		duplicate    bool
		publish      bool
	}{
		{"verified v10 refund", 10, false, true},
		{"ambiguous completion", 10, true, false},
		{"unexplained change in v11", 11, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupVersionServiceTestDB(t)
			require.NoError(t, db.AutoMigrate(&model.TaskBillingDelivery{}, &model.SystemTask{}, &model.SystemTaskLock{}, &model.Token{}, &model.CustomerExportJob{}))
			prepareDailyReportExportTest(t)
			ctx := t.Context()
			now := time.Now().In(model.UsageAnalyticsZone())
			today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
			yesterday, day := today.AddDate(0, 0, -1), today.AddDate(0, 0, -30)
			const taskID, runner = "export-fixture", "runner"
			start := day.Unix()
			require.NoError(t, db.Create(&model.User{Id: 7, Username: "fixture"}).Error)
			task, delivery := imageStatementRefundFixture(t, model.BillingReconciliationModePerImage, start+10)
			require.NoError(t, db.Create(task).Error)
			delivery.TaskRowID = task.ID
			log, err := BuildTaskBillingDeliveryLog(task, delivery)
			require.NoError(t, err)
			log.CreatedAt = delivery.CreatedAt
			log.RequestId = fmt.Sprintf("task-billing:%d:complete", task.ID)
			var metadata map[string]any
			require.NoError(t, common.UnmarshalJsonStr(log.Other, &metadata))
			admin, ok := metadata["admin_info"].(map[string]any)
			require.True(t, ok)
			delete(admin, model.StatementOriginalQuotaLogKey)
			delete(admin, model.StatementImageRefundModeLogKey)
			delete(admin, model.StatementImagePrechargeLogKey)
			raw, err := common.Marshal(metadata)
			require.NoError(t, err)
			log.Other = string(raw)
			require.NoError(t, db.Create(log).Error)
			if tc.duplicate {
				duplicate := *log
				duplicate.Id = 0
				require.NoError(t, db.Create(&duplicate).Error)
			}
			other := *task
			other.ID, other.TaskID = 0, "independent-unknown-task"
			require.NoError(t, db.Create(&other).Error)
			for _, date := range []time.Time{yesterday, day} {
				require.NoError(t, model.BuildBillingReportDay(ctx, date.Unix(), taskID, runner, nil, nil))
				require.NoError(t, model.BuildUsageReportDay(ctx, date.Format(time.DateOnly), taskID, runner, nil))
			}
			var prior string
			require.NoError(t, db.Table("usage_report_days").Where("start = ?", start).Pluck("generation", &prior).Error)
			require.NotEmpty(t, prior)
			require.NoError(t, db.Table("usage_report_days").Where("start = ?", start).Update("meter_version", tc.priorVersion).Error)
			require.NoError(t, db.Create(&delivery).Error)
			require.NoError(t, model.RequestBillingReportRebuild(ctx, day.Format(time.DateOnly)))
			retryAt := now.Unix() - 1
			const retiredGeneration = "retired-billing-fixture"
			if tc.priorVersion == 10 {
				retryAt = now.Add(23 * time.Hour).Unix()
				require.NoError(t, db.Table("billing_report_generations").Create(map[string]any{
					"id": retiredGeneration, "start": start - 86400, "published": false, "created_at": start, "retired_at": start,
				}).Error)
				require.NoError(t, db.Table("billing_report_lines").Create(map[string]any{
					"generation": retiredGeneration, "source_id": log.Id, "user_id": log.UserId,
				}).Error)
			}
			require.NoError(t, db.Table("daily_report_retries").Create(map[string]any{
				"start": start, "kind": model.DailyReportUsage, "release_version": 14,
				"coverage_issue": true, "failure_reason": "coverage", "retry_at": retryAt,
			}).Error)

			_, err = runScheduledDailyReportPass(ctx, &model.SystemTask{TaskID: taskID}, runner, context.Context.Err)
			if tc.priorVersion == 10 {
				var retained int64
				require.NoError(t, db.Table("billing_report_lines").Where("generation = ?", retiredGeneration).Count(&retained).Error)
				assert.EqualValues(t, 1, retained)
			}
			var current string
			require.NoError(t, db.Table("usage_report_days").Where("start = ?", start).Pluck("generation", &current).Error)
			if !tc.publish {
				require.Error(t, err)
				assert.True(t, model.IsDailyReportCoverageIssue(err))
				assert.Equal(t, prior, current)
				return
			}
			require.NoError(t, err)
			assert.NotEqual(t, prior, current)
			period, err := model.ResolveUsageAnalyticsPeriod("day", day.Format(time.DateOnly), now.Unix())
			require.NoError(t, err)
			view, report, err := model.GetPublishedUsageCustomerByBillingMode(ctx, period, 7, task.Properties.OriginModelName)
			require.NoError(t, err)
			assert.Empty(t, report.RebuildingDays)
			require.Len(t, view.Keys, 1)
			callsByMode := make(map[string]int64)
			for _, leaf := range view.Keys[0].Models {
				callsByMode[leaf.BillingMode] = leaf.Total.TotalCalls
				assert.Zero(t, leaf.Total.NetQuota)
				if leaf.BillingMode == model.BillingReconciliationModePerImage {
					assert.Zero(t, leaf.Total.ImageCount)
				}
			}
			assert.Equal(t, map[string]int64{model.BillingReconciliationModePerImage: 1, model.BillingReconciliationModeUnknown: 1}, callsByMode)
			var retries int64
			require.NoError(t, db.Table("daily_report_retries").Where("start = ?", start).Count(&retries).Error)
			assert.Zero(t, retries)
		})
	}
}
