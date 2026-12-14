package model

import (
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestImageLogMeterSeparatesDeliveryFromPrice(t *testing.T) {
	for _, tc := range []struct {
		name, other              string
		count, completed, tokens int
	}{
		{"two delivered, one billed", `{"request_path":"/v1/images/generations","model_price":0.04,"billing_unit":"request","image_count":1,"completed_image_count":2,"admin_info":{"internal":"private"}}`, 1, 2, 0},
		{"legacy without counts", `{"request_path":"/v1/images/edits","model_price":0.04}`, 0, 0, 0},
		{"token image", `{"request_path":"/v1/images/generations","model_ratio":1,"billing_unit":"token","completed_image_count":1}`, 0, 0, 9},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := Log{Type: LogTypeConsume, Quota: 20000, PromptTokens: 4, CompletionTokens: 5, Other: tc.other}
			row := l
			_, err := formatLogPage(t.Context(), []*Log{&row}, 7, 0, common.RoleCommonUser)
			require.NoError(t, err)
			assert.Equal(t, tc.tokens, row.PromptTokens+row.CompletionTokens)
			assert.NotContains(t, row.Other, "private")
			fact := customerExportScanFact(customerBillingLogScanRow(&l))
			parsed := parseBillingReconciliationLog(fact)
			var provider ProviderBillingUsage
			accumulateProviderBillingLog(&provider, fact, parsed)
			assert.EqualValues(t, tc.tokens, provider.InputTokens+provider.OutputTokens)
			require.NoError(t, attachUsageLogBillingFacts(&l, nil))
			assert.Equal(t, tc.tokens, l.PromptTokens+l.CompletionTokens)
			assert.Equal(t, 20000, l.Quota)
			if tc.tokens > 0 {
				assert.NotContains(t, row.Other, "per_image")
				return
			}
			for _, raw := range []string{row.Other, l.Other} {
				var out struct {
					Completed int               `json:"completed_image_count"`
					Facts     CustomerExportRow `json:"billing_facts"`
				}
				require.NoError(t, common.UnmarshalJsonStr(raw, &out))
				assert.Equal(t, BillingReconciliationModePerImage, out.Facts.BillingMode)
				assert.Equal(t, tc.completed, out.Completed)
				if tc.count == 0 {
					assert.Nil(t, out.Facts.BillableImageCount)
				} else {
					require.NotNil(t, out.Facts.BillableImageCount)
					assert.EqualValues(t, tc.count, *out.Facts.BillableImageCount)
				}
			}
		})
	}
}

func TestImageDeliveryTokenStatisticsAndReplay(t *testing.T) {
	db := setupUsageAnalyticsTestDB(t)
	require.NoError(t, db.AutoMigrate(&QuotaData{}))
	previous := common.DataExportEnabled
	common.DataExportEnabled = true
	t.Cleanup(func() { common.DataExportEnabled = previous })
	require.NoError(t, db.Create(&User{Id: 7, Username: "fixture"}).Error)
	for i, tc := range []struct {
		name                string
		unit                billingexpr.BillingUnit
		legacy, initialOnly bool
		logged, stat        int
	}{
		{"per image", billingexpr.BillingUnitRequest, false, false, 0, 0},
		{"old per image", billingexpr.BillingUnitRequest, true, false, 11, 0},
		{"token", billingexpr.BillingUnitToken, false, false, 11, 11},
		{"initial only retains usage on first delivery", billingexpr.BillingUnitRequest, false, true, 11, 0},
		{"initial only resumes a zero-token delivery", billingexpr.BillingUnitRequest, true, true, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calc := &billingexpr.Calculation{BillingUnit: tc.unit}
			if tc.unit == billingexpr.BillingUnitRequest {
				calc.ImageCount = common.GetPointer(1)
			}
			task := Task{TaskID: fmt.Sprintf("fixture%d", i), UserId: 7, ChannelId: i + 1, ClientProtocol: TaskClientProtocolImageOpenAIV1, Status: TaskStatusSuccess}
			task.Properties.OriginModelName = "images"
			task.PrivateData.BillingContext = &TaskBillingContext{SettlementCalculation: calc}
			if tc.initialOnly {
				task.PrivateData.BillingContext = &TaskBillingContext{InitialCalculation: calc}
			}
			task.PrivateData.ImageTask = &TaskImageExecutionData{Usage: &dto.Usage{PromptTokens: 5, CompletionTokens: 6}}
			require.NoError(t, db.Create(&task).Error)
			event := TaskBillingDelivery{TaskRowID: task.ID, Event: "complete", AfterQuota: 20000, CreatedAt: 3600}
			require.NoError(t, db.Create(&event).Error)
			raw, err := common.Marshal(map[string]any{"task_id": task.TaskID, "task_billing_event": "create", "billing_calculation": calc})
			require.NoError(t, err)
			req := fmt.Sprintf("task-billing:%d:complete", task.ID)
			build := func(*Task, TaskBillingDelivery) (*Log, error) {
				return &Log{RequestId: req, CreatedAt: 3600, Type: LogTypeConsume, UserId: 7, ChannelId: task.ChannelId, ModelName: "images", Quota: 20000, PromptTokens: 5, CompletionTokens: 6, Other: string(raw)}, nil
			}
			if tc.legacy {
				old, err := build(&task, event)
				require.NoError(t, err)
				if tc.initialOnly {
					old.PromptTokens, old.CompletionTokens = 0, 0
				}
				require.NoError(t, db.Create(old).Error)
			}
			require.NoError(t, DeliverTaskBillingLog(t.Context(), event.ID, build))
			require.NoError(t, DeliverTaskBillingLog(t.Context(), event.ID, build))
			var rows []Log
			require.NoError(t, db.Where("request_id = ?", req).Find(&rows).Error)
			require.Len(t, rows, 1)
			assert.Equal(t, tc.logged, rows[0].PromptTokens+rows[0].CompletionTokens)
			require.NoError(t, db.First(&event, event.ID).Error)
			require.Positive(t, event.DeliveredAt)
			assert.True(t, archiveDeliveryMatches(&task, event, rows[0]))
			mismatch := rows[0]
			mismatch.Quota++
			assert.False(t, archiveDeliveryMatches(&task, event, mismatch))
			var totals []QuotaData
			require.NoError(t, db.Where("channel_id = ?", task.ChannelId).Find(&totals).Error)
			require.Len(t, totals, 1)
			assert.EqualValues(t, tc.stat, totals[0].TokenUsed)
			assert.EqualValues(t, 20000, totals[0].Quota)
		})
	}
}
