package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModelSquareOrderUsesVisibleContractAndBatchPrices(t *testing.T) {
	admin, user, contract := setupCustomerContractControllerDB(t)
	previousExpressions, err := common.Marshal(billing_setting.GetBatchBillingExprCopy())
	require.NoError(t, err)
	previousOrder := *operation_setting.GetModelSquareSetting()
	previousExport := common.DataExportEnabled
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
			"batch_billing_setting.batch_billing_expr": string(previousExpressions),
		}))
		*operation_setting.GetModelSquareSetting() = previousOrder
		common.DataExportEnabled = previousExport
	})
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"batch_billing_setting.batch_billing_expr": `{"default-model":"p * 7","batch-only":"p * 3"}`,
	}))
	common.DataExportEnabled = true
	*operation_setting.GetModelSquareSetting() = operation_setting.ModelSquareSetting{
		SortMode: operation_setting.ModelSquareSortManual, SortMetric: operation_setting.ModelSquareMetricTokens,
		SortDays: 30, SortModels: []string{"outside-model", "batch-only", "default-model", "contract-model"},
	}
	batch := model.Channel{
		Type: constant.ChannelTypeAzureBatch, Status: common.ChannelStatusEnabled,
		Group: "default", Models: "default-model,batch-only",
	}
	require.NoError(t, model.DB.Create(&batch).Error)
	rules := make([]model.CustomerContractEntityRuleInput, 0, len(contract.Rules)+1)
	for _, rule := range contract.Rules {
		rules = append(rules, model.CustomerContractEntityRuleInput{
			PublicModel: rule.PublicModel, ChannelId: rule.ChannelId, RouteGroup: rule.RouteGroup, RatioUnits: rule.RatioUnits,
		})
	}
	rules = append(rules, model.CustomerContractEntityRuleInput{
		PublicModel: "default-model", ChannelId: batch.Id, RouteGroup: "default", RatioUnits: 90_000_000,
	})
	_, err = model.ReplaceCustomerContractEntity(model.ReplaceCustomerContractEntityParams{
		ContractId: contract.Id, AdminUserId: admin.Id, ExpectedVersion: contract.Version,
		Name: contract.Name, Reason: "include a Batch source for a contracted model", Rules: rules,
	})
	require.NoError(t, err)
	service.ResetContractEntityCacheForTest()
	require.NoError(t, model.DB.AutoMigrate(&model.QuotaData{}))
	now := time.Now().Unix()
	require.NoError(t, model.DB.Create(&[]model.QuotaData{
		{ModelName: "outside-model", CreatedAt: now, Count: 400, TokenUsed: 400},
		{ModelName: "batch-only", CreatedAt: now, Count: 30, TokenUsed: 100},
		{ModelName: "contract-model", CreatedAt: now, Count: 20, TokenUsed: 200},
		{ModelName: "default-model", CreatedAt: now, Count: 10, TokenUsed: 300},
	}).Error)

	contractQuery := fmt.Sprintf("contract_id=%d", contract.Id)
	for _, tc := range []struct {
		name, query string
		want        service.ModelSquareOrder
	}{
		{"contract", contractQuery, service.ModelSquareOrder{
			Recommended: []string{"default-model", "contract-model"},
			Requests:    []string{"contract-model", "default-model"}, Tokens: []string{"default-model", "contract-model"},
		}},
		{"batch", "execution_mode=batch", service.ModelSquareOrder{
			Recommended: []string{"batch-only", "default-model"},
			Requests:    []string{"batch-only", "default-model"}, Tokens: []string{"default-model", "batch-only"},
		}},
		{"contract batch", contractQuery + "&execution_mode=batch", service.ModelSquareOrder{
			Recommended: []string{"default-model"}, Requests: []string{"default-model"}, Tokens: []string{"default-model"},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Set("id", user.Id)
			common.SetContextKey(c, constant.ContextKeyUserGroup, user.Group)
			c.Request = httptest.NewRequest(http.MethodGet, "/api/pricing?"+tc.query, nil)
			GetPricing(c)

			require.Equal(t, http.StatusOK, recorder.Code)
			var body struct {
				Success    bool                     `json:"success"`
				ModelOrder service.ModelSquareOrder `json:"model_order"`
			}
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &body))
			require.True(t, body.Success)
			assert.Equal(t, tc.want, body.ModelOrder)
		})
	}
}
