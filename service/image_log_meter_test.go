package service

import (
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestImageLogMeterUsesSettledTierAndKeepsReplayInputsPrivate(t *testing.T) {
	const expr = `p > 10 ? tier("image", fixed(0.04)) * image_count : tier("flat", fixed(0.10))`
	for _, tc := range []struct {
		tier                 string
		input, logged, quota int
	}{
		{"image", 42, 0, 40000},
		{"flat", 5, 8, 50000},
	} {
		t.Run(tc.tier, func(t *testing.T) {
			info := &relaycommon.RelayInfo{OriginModelName: "test", TieredBillingSnapshot: tieredTestSnapshot(expr, 50000)}
			params := billingexpr.TokenParams{P: float64(tc.input), C: 3, Len: float64(tc.input)}
			result, err := billingexpr.ComputeTieredQuotaWithRequest(info.TieredBillingSnapshot, params, billingexpr.RequestInput{ImageCount: common.GetPointer(2)})
			require.NoError(t, err)
			require.Equal(t, tc.tier, result.MatchedTier)
			summary := textQuotaSummary{PromptTokens: tc.input, CompletionTokens: 3, TotalTokens: tc.input + 3, Quota: result.ActualQuotaAfterGroup}
			other := model.NewLogOther()
			InjectTieredBillingInfo(other, info, &result)
			inputs := projectImageLogMeter(other, info, &result, &summary, params)
			appendBillingStatementSnapshot(info, other, inputs)
			assert.Equal(t, tc.logged, summary.PromptTokens+summary.CompletionTokens)
			assert.Equal(t, tc.quota, summary.Quota)
			assert.True(t, summary.hasBillableUsage())
			assert.NotContains(t, other.Snapshot(), "billing_tokens")
			var saved struct {
				Admin struct {
					Statement struct {
						Tokens map[string]float64 `json:"billing_tokens"`
					} `json:"statement_snapshot"`
				} `json:"admin_info"`
			}
			require.NoError(t, common.UnmarshalJsonStr(other.JSONString(), &saved))
			if tc.tier == "image" {
				assert.Equal(t, params.P, saved.Admin.Statement.Tokens["p"])
			} else {
				assert.Nil(t, saved.Admin.Statement.Tokens)
			}
		})
	}
}

func TestNativeImageLogMeterKeepsActualAndChargedCountsSeparate(t *testing.T) {
	info := &relaycommon.RelayInfo{Request: &dto.ImageRequest{}}
	info.PriceData.UsePrice = true
	info.PriceData.AddOtherRatio("n", 1)
	other := model.NewLogOther()
	other.SetPublic("completed_image_count", 2)
	summary := textQuotaSummary{PromptTokens: 1, TotalTokens: 1, Quota: 15120}
	projectImageLogMeter(other, info, nil, &summary, billingexpr.TokenParams{})
	assert.Zero(t, summary.PromptTokens)
	assert.Equal(t, 15120, summary.Quota)
	assert.True(t, summary.hasBillableUsage())
	assert.Equal(t, 1, other.Snapshot()["image_count"])
	assert.Equal(t, 2, other.Snapshot()["completed_image_count"])
}

func TestImageDeliveryResumeChecksFrozenChargeAndFinalTier(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		changeAmount, tokenSettlement bool
	}{
		{name: "existing zero-token log with initial evidence only"},
		{name: "changed charge", changeAmount: true},
		{name: "final tier uses tokens", tokenSettlement: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			truncate(t)
			seedUser(t, 9918, 900)
			task := newWorkerImageTask(9918, 100)
			task.Status = model.TaskStatusSuccess
			task.Properties.OriginModelName = "test-image"
			task.PrivateData.TokenId = task.AppID
			task.PrivateData.ImageTask.Usage = &dto.Usage{PromptTokens: 5, CompletionTokens: 6, TotalTokens: 11}
			task.PrivateData.BillingContext = &model.TaskBillingContext{InitialCalculation: &billingexpr.Calculation{BillingUnit: billingexpr.BillingUnitRequest, ImageCount: common.GetPointer(1), Quota: 100}}
			if tc.tokenSettlement {
				task.PrivateData.AsyncBilling = &model.TaskAsyncBillingContext{State: model.TaskBillingStateSettled}
				setTaskCalculation(task, &billingexpr.Calculation{BillingUnit: billingexpr.BillingUnitToken, Quota: 100}, "settlement")
			}
			require.NoError(t, model.DB.Create(task).Error)
			event := model.TaskBillingDelivery{TaskRowID: task.ID, Event: "complete", CreatedAt: 1100, BeforeQuota: 100, AfterQuota: 100}
			require.NoError(t, model.DB.Create(&event).Error)
			log, err := BuildTaskBillingDeliveryLog(task, event)
			require.NoError(t, err)
			log.RequestId = fmt.Sprintf("task-billing:%d:complete", task.ID)
			log.CreatedAt = event.CreatedAt
			log.PromptTokens, log.CompletionTokens = 0, 0
			if tc.changeAmount {
				log.Quota++
			}
			require.NoError(t, model.LOG_DB.Create(log).Error)
			err = model.DeliverTaskBillingLog(t.Context(), event.ID, BuildTaskBillingDeliveryLog)
			require.NoError(t, model.DB.First(&event, event.ID).Error)
			if tc.changeAmount || tc.tokenSettlement {
				require.ErrorContains(t, err, "conflicts with frozen event")
				assert.Zero(t, event.DeliveredAt)
				return
			}
			require.NoError(t, err)
			require.Positive(t, event.DeliveredAt)
			statement, err := model.GetBillingCustomerStatement(t.Context(), task.UserId, 1000, 1200, "api_key", 0, "", "")
			require.NoError(t, err)
			assert.EqualValues(t, 100, statement.Summary.NetQuota)
			assert.EqualValues(t, 1, statement.Summary.Requests)
		})
	}
}
