package service

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	hosttypes "github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStatementImageCompletionPreservesCachedUsageWithoutDoubleSettlement(t *testing.T) {
	truncate(t)
	seedImageTaskUser(t, 1830, 100000)
	seedToken(t, 1831, 1830, "image-statement-token", 100000)
	seedChannel(t, 42)
	task := newWorkerImageTask(1830, 300)
	task.Properties.OriginModelName = "public-image"
	task.PrivateData.TokenId = 1831
	task.PrivateData.AsyncBilling = &model.TaskAsyncBillingContext{State: model.TaskBillingStatePending}
	task.PrivateData.BillingContext = &model.TaskBillingContext{OriginModelName: "public-image", GroupRatio: 1, ModelRatio: 1,
		ContractFact: &hosttypes.ContractBillingFact{UserId: 1830, PublicModel: "public-image", ContractVersion: 1, RatioUnits: 80000000}}
	task.PrivateData.ImageTask.Price = &hosttypes.PriceData{ModelRatio: 1, CompletionRatio: 1, CacheRatio: 0.1,
		CacheCreationRatio: 1.25, GroupRatioInfo: hosttypes.GroupRatioInfo{GroupRatio: 1}}
	require.NoError(t, model.InsertImageTask(model.ImageTaskInsertParams{Task: task,
		GlobalScope: model.ImageTaskAdmissionScopeGlobal(), AppScope: model.ImageTaskAdmissionScopeApp(task.UserId, task.AppID)}))
	reported := true
	won, err := model.FinishImageTaskSuccess(task, []model.TaskImageArtifact{{ObjectKey: "test-statement-image"}},
		&dto.Usage{CacheReadTokensReported: &reported, CacheWriteTokensReported: &reported, PromptTokens: 1000, CompletionTokens: 20, TotalTokens: 1020,
			ImageTokenUsage:     &dto.ImageTokenUsage{ImageInput: common.GetPointer(0)},
			PromptTokensDetails: dto.InputTokenDetails{CachedTokens: 800, CacheWriteTokens: 100}})
	require.NoError(t, err)
	require.True(t, won)
	settleImageTaskBilling(context.Background(), task)
	settleImageTaskBilling(context.Background(), reloadTask(t, task.ID))
	DeliverTaskBillingLogs(context.Background(), task.ID, 10)
	assert.Equal(t, 99740, getUserQuota(t, 1830))
	assert.Equal(t, 99740, getTokenRemainQuota(t, 1831))
	var log model.Log
	require.NoError(t, model.LOG_DB.Where("user_id = ? AND type = ?", 1830, model.LogTypeConsume).First(&log).Error)
	var fields map[string]interface{}
	require.NoError(t, common.UnmarshalJsonStr(log.Other, &fields))
	assert.Equal(t, true, fields["cache_write_tokens_reported"])
	assert.Equal(t, true, fields["cache_read_tokens_reported"], "the persisted completion usage must reach its log")
	var evidence struct {
		Admin struct {
			Usage *dto.ImageTokenUsage `json:"image_token_usage"`
		} `json:"admin_info"`
	}
	require.NoError(t, common.UnmarshalJsonStr(log.Other, &evidence))
	require.NotNil(t, evidence.Admin.Usage)
	require.NotNil(t, evidence.Admin.Usage.ImageInput)
	assert.Zero(t, *evidence.Admin.Usage.ImageInput)
	assert.Nil(t, evidence.Admin.Usage.TextInput)
}

func TestStatementTextSettlementPreservesCachedUsageAndContractCharge(t *testing.T) {
	for _, semantic := range []string{"openai", "anthropic", "legacy_claude_conversion"} {
		t.Run(semantic, func(t *testing.T) {
			truncate(t)
			seedUser(t, 1820, 100000)
			seedToken(t, 1821, 1820, "statement-test-token", 100000)
			seedChannel(t, 1822)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
			c.Set("token_name", "statement-key")
			info := &relaycommon.RelayInfo{
				UserId: 1820, UserQuota: 100000, TokenId: 1821, TokenKey: "statement-test-token",
				UsingGroup: "default", UserGroup: "default", TokenGroup: "default",
				OriginModelName: "public-text", BillingModelName: "price-text",
				StartTime: time.Now(), FirstResponseTime: time.Now(),
				ChannelMeta:         &relaycommon.ChannelMeta{ChannelId: 1822, ChannelType: constant.ChannelTypeOpenAI},
				ContractBillingFact: &hosttypes.ContractBillingFact{UserId: 1820, PublicModel: "public-text", ContractVersion: 1, RatioUnits: 80000000},
				PriceData: hosttypes.PriceData{ModelRatio: 1, CompletionRatio: 1, CacheRatio: 0.1, CacheCreationRatio: 1.25,
					CacheCreation5mRatio: 1.25, GroupRatioInfo: hosttypes.GroupRatioInfo{GroupRatio: 1}},
			}
			usage := &dto.Usage{PromptTokens: 1000, CompletionTokens: 20, TotalTokens: 1020,
				PromptTokensDetails: dto.InputTokenDetails{CachedTokens: 800, CachedCreationTokens: 100}}
			if semantic != "openai" {
				usage.PromptTokens = 100
				if semantic == "anthropic" {
					usage.UsageSemantic = "anthropic"
				} else {
					usage.ClaudeCacheCreation5mTokens = 100
				}
			}
			require.Nil(t, PreConsumeBilling(c, 300, info))
			PostTextConsumeQuota(c, info, usage, nil)
			var log model.Log
			require.NoError(t, model.LOG_DB.Where("user_id=? AND type=?", 1820, model.LogTypeConsume).Take(&log).Error)
			assert.Equal(t, 260, log.Quota)
			var usageFields map[string]any
			require.NoError(t, common.UnmarshalJsonStr(log.Other, &usageFields))
			assert.EqualValues(t, 800, usageFields["cache_tokens"])
			assert.Equal(t, 99740, getUserQuota(t, 1820))
			assert.Equal(t, 99740, getTokenRemainQuota(t, 1821))
		})
	}
}

func TestStatementBatchKeepsInt64UsageAcrossSettlementAndDetail(t *testing.T) {
	c, request, _ := batchLifecycleFixture(t, 200, `{"id":"provider-1","status":"validating"}`)
	created, err := CreateBatchJob(c, request)
	require.NoError(t, err)
	job := created.Job
	// Exercise the persisted line-fact boundary, independently of provider I/O.
	require.NoError(t, model.DB.Model(job).Update("upstream_status", "completed").Error)
	lines := []model.BatchJobLine{
		{JobId: job.Id, CustomId: "a", Status: "completed", InputTokens: 1300000000, OutputTokens: 1500000000, CachedTokens: 1100000000, TotalTokens: 2800000000, FinalQuota: 10},
		{JobId: job.Id, CustomId: "b", Status: "completed", InputTokens: 1300000000, OutputTokens: 1500000000, CachedTokens: 1100000000, TotalTokens: 2800000000, FinalQuota: 10},
	}
	require.NoError(t, model.CommitBatchResultLines(job, lines))
	target, err := settleBatchJobTarget(job)
	require.NoError(t, err)
	require.Equal(t, 20, target)
	require.NoError(t, applyBatchSettlement(context.Background(), job, target))
	require.NoError(t, applyBatchSettlement(context.Background(), job, target))
	var stored []model.BatchJobLine
	require.NoError(t, model.DB.Where("job_id=?", job.Id).Order("id").Find(&stored).Error)
	require.Len(t, stored, 2)
	assert.EqualValues(t, 2600000000, stored[0].InputTokens+stored[1].InputTokens)
	assert.EqualValues(t, 3000000000, stored[0].OutputTokens+stored[1].OutputTokens)
	assert.EqualValues(t, 2200000000, stored[0].CachedTokens+stored[1].CachedTokens)
	assert.Equal(t, 99980, getUserQuota(t, 1701))
}
