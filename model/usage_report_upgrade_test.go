package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUsageMeterUpgradeChecksOldOutputBeforeLateConsumption(t *testing.T) {
	for _, loseOutput := range []bool{false, true} {
		name := "accepts late consumption"
		if loseOutput {
			name = "rejects confirmed output loss"
		}
		t.Run(name, func(t *testing.T) {
			db, start, _ := setupBillingReportTest(t)
			date := time.Unix(start, 0).In(UsageAnalyticsZone()).Format(time.DateOnly)
			const imageUsage = `{"billing_unit":"token","image_token_usage":{"image_output":20}}`
			log := Log{UserId: 7, TokenId: 11, ChannelId: 21, ModelName: "image", Type: LogTypeConsume,
				CreatedAt: start + 1, RequestId: "original", PromptTokens: 20, CompletionTokens: 30, Quota: 10,
				Other: imageUsage}
			require.NoError(t, db.Create(&log).Error)
			require.NoError(t, BuildUsageReportDay(t.Context(), date, "billing-test", "runner", nil))
			var old usageReportDay
			require.NoError(t, db.Where("start = ?", start).Take(&old).Error)
			require.NoError(t, db.Model(&old).Update("meter_version", imageEvidenceUsageMeterVersion).Error)
			if loseOutput {
				require.NoError(t, db.Model(&log).Update("other", `{"billing_unit":"token"}`).Error)
			}
			log.Id, log.RequestId, log.CreatedAt, log.Other = 0, "late", start+2, imageUsage
			require.NoError(t, db.Create(&log).Error)

			err := BuildUsageReportDay(t.Context(), date, "billing-test", "runner", nil)
			var current usageReportDay
			require.NoError(t, db.Where("start = ?", start).Take(&current).Error)
			if loseOutput {
				require.ErrorIs(t, err, errDailyReportCoverageDecreased)
				assert.Equal(t, old.Generation, current.Generation)
				return
			}
			require.NoError(t, err)
			assert.NotEqual(t, old.Generation, current.Generation)
			period, err := ResolveUsageAnalyticsPeriod(UsageAnalyticsPeriodDay, date, start+2*billingReportDaySeconds)
			require.NoError(t, err)
			view, _, err := GetPublishedUsageCustomer(t.Context(), period, 7, "")
			require.NoError(t, err)
			assert.EqualValues(t, 40, view.Total.TokenDetails["image_output"])
			assert.EqualValues(t, 20, view.Total.NetQuota)
		})
	}
}

func TestUsageMeterUpgradeReplaysBeforeCrossDayRefund(t *testing.T) {
	for _, verified := range []bool{true, false} {
		name := "accepts delivered refund"
		if !verified {
			name = "rejects refund with conflicting amount"
		}
		t.Run(name, func(t *testing.T) {
			db, start, _ := setupBillingReportTest(t)
			date := time.Unix(start, 0).In(UsageAnalyticsZone()).Format(time.DateOnly)
			task := Task{TaskID: "refunded-task", UserId: 7, ChannelId: 21, Platform: "video", Status: TaskStatusSuccess,
				FinishTime: start + 10, BillingState: TaskBillingStateSettled, Quota: 100,
				Properties: Properties{OriginModelName: "video"}, PrivateData: TaskPrivateData{TokenId: 11}}
			require.NoError(t, db.Create(&task).Error)
			require.NoError(t, db.Create(&Log{UserId: 7, TokenId: 11, ChannelId: 21,
				RequestId: usageDeliveryRequestID(task.ID, "create"), Type: LogTypeConsume,
				CreatedAt: start + 1, Quota: 100, PromptTokens: 20, CompletionTokens: 30,
				Other: `{"contract_applicable":false,"group_ratio":1,"model_ratio":1}`}).Error)
			require.NoError(t, BuildUsageReportDay(t.Context(), date, "billing-test", "runner", nil))
			var old usageReportDay
			require.NoError(t, db.Where("start = ?", start).Take(&old).Error)
			require.NoError(t, db.Model(&old).Update("meter_version", imageEvidenceUsageMeterVersion).Error)

			refundAt := start + billingReportDaySeconds + 1
			require.NoError(t, db.Model(&task).Update("quota", 0).Error)
			require.NoError(t, db.Create(&Log{UserId: 7, TokenId: 11, ChannelId: 21,
				RequestId: usageDeliveryRequestID(task.ID, "customer_refund"), Type: LogTypeRefund,
				CreatedAt: refundAt, Quota: 100, Other: `{"task_billing_event":"customer_refund"}`}).Error)
			event := TaskBillingDelivery{TaskRowID: task.ID, Event: "customer_refund", BeforeQuota: 100,
				CreatedAt: refundAt, DeliveredAt: refundAt}
			if !verified {
				event.BeforeQuota++
			}
			require.NoError(t, db.Create(&event).Error)

			err := BuildUsageReportDay(t.Context(), date, "billing-test", "runner", nil)
			var current usageReportDay
			require.NoError(t, db.Where("start = ?", start).Take(&current).Error)
			assert.Equal(t, old.SourceRows, current.SourceRows, "the refund does not add an in-day log")
			if !verified {
				require.ErrorIs(t, err, errDailyReportCoverageDecreased)
				assert.Equal(t, old.Generation, current.Generation)
				return
			}
			require.NoError(t, err)
			assert.NotEqual(t, old.Generation, current.Generation)
			period, err := ResolveUsageAnalyticsPeriod(UsageAnalyticsPeriodDay, date, start+2*billingReportDaySeconds)
			require.NoError(t, err)
			view, _, err := GetPublishedUsageCustomer(t.Context(), period, 7, "")
			require.NoError(t, err)
			assert.EqualValues(t, 100, view.Total.GrossQuota)
			assert.EqualValues(t, 100, view.Total.RefundQuota)
			assert.Zero(t, view.Total.NetQuota)
		})
	}
}
