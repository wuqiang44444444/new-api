package controller

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestChannelTPMBulkAndPartialUpdate(t *testing.T) {
	db := setupAssetTenantControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.ChannelBulkReceipt{}, &model.SystemTask{}))
	ch := model.Channel{Type: constant.ChannelTypeOpenAI, Name: "capacity", Key: "fixture", Models: "text", Group: "default", Status: common.ChannelStatusEnabled}
	require.NoError(t, db.Create(&ch).Error)
	require.NoError(t, ch.AddAbilities(db))
	require.NotNil(t, ch.TPMLimit)
	assert.Zero(t, *ch.TPMLimit)
	revision := model.ChannelAlertRevision(&ch)
	for _, tc := range []struct {
		value   any
		success bool
		want    int64
	}{
		{5000000, true, 5000000}, {-1, false, 5000000}, {1.5, false, 5000000}, {model.MaxChannelTPM + 1, false, 5000000}, {nil, true, 5000000}, {0, true, 0},
	} {
		item := gin.H{"action": "update", "id": ch.Id}
		if tc.value != nil {
			item["tpm_limit"] = tc.value
		} else {
			item["remark"] = "no capacity change"
		}
		out := bulkRequest(t, ApplyChannelBulk, gin.H{"items": []gin.H{item}})
		require.Equal(t, tc.success, out.Success, out.Error)
		var current model.Channel
		require.NoError(t, db.First(&current, ch.Id).Error)
		require.NotNil(t, current.TPMLimit)
		assert.Equal(t, tc.want, *current.TPMLimit)
		assert.Equal(t, revision, model.ChannelAlertRevision(&current))
	}
}

func TestChannelTPMBeforeBillingHTTP(t *testing.T) {
	fx := newNativeRelayErrorFixture(t)
	oldCache, oldRetry := common.MemoryCacheEnabled, common.RetryTimes
	common.MemoryCacheEnabled, common.RetryTimes = false, 0
	t.Cleanup(func() { common.MemoryCacheEnabled, common.RetryTimes = oldCache, oldRetry })
	const name = "tpm-fixture"
	// If pricing runs before admission this unaffordable request fails with a quota error.
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"tpm-fixture":100}`))
	var provider model.Channel
	require.NoError(t, fx.db.First(&provider, fx.user.Id).Error)
	for i := 1; i <= 2; i++ {
		ch := model.Channel{Id: i, Type: constant.ChannelTypeOpenAI, Name: "capacity", Models: name, Group: "default", Status: common.ChannelStatusEnabled, Key: "fixture", BaseURL: provider.BaseURL, Priority: common.GetPointer(int64(3 - i)), TPMLimit: common.GetPointer(int64(1))}
		require.NoError(t, fx.db.Create(&ch).Error)
		require.NoError(t, ch.AddAbilities(fx.db))
	}
	for _, tc := range []struct {
		path              string
		format            types.RelayFormat
		body, field, want string
	}{
		{"/v1/chat/completions", types.RelayFormatOpenAI, `{"model":"tpm-fixture","messages":[{"role":"user","content":"hello world"}]}`, "error.code", "tpm_limit_exceeded"},
		{"/v1/completions", types.RelayFormatOpenAI, `{"model":"tpm-fixture","prompt":"hello world"}`, "error.code", "tpm_limit_exceeded"},
		{"/v1/messages", types.RelayFormatClaude, `{"model":"tpm-fixture","stream":true,"max_tokens":20,"messages":[{"role":"user","content":"hello world"}]}`, "error.type", "tpm_limit_exceeded"},
		{"/v1/responses", types.RelayFormatOpenAIResponses, `{"model":"tpm-fixture","input":"hello world"}`, "error.code", "tpm_limit_exceeded"},
		{"/v1beta/models/tpm-fixture:generateContent", types.RelayFormatGemini, `{"contents":[{"parts":[{"text":"hello world"}]}]}`, "error.status", "RESOURCE_EXHAUSTED"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			engine := gin.New()
			attempts := -1
			path := tc.path
			if tc.format == types.RelayFormatGemini {
				path = "/v1beta/models/*action"
			}
			engine.POST(path, func(c *gin.Context) {
				common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
				common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
				common.SetContextKey(c, constant.ContextKeyUserId, fx.user.Id)
				common.SetContextKey(c, constant.ContextKeyTokenId, fx.token.Id)
			}, middleware.Distribute(), func(c *gin.Context) {
				Relay(c, tc.format)
				attempts = service.RequestPolicy(c).Attempts
				assert.Empty(t, c.GetStringSlice("use_channel"))
			})
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			engine.ServeHTTP(w, req)
			require.Equal(t, http.StatusTooManyRequests, w.Code)
			assert.Equal(t, "61", w.Header().Get("Retry-After"))
			assert.Equal(t, tc.want, gjson.Get(w.Body.String(), tc.field).String())
			assert.Zero(t, attempts)
			assert.Zero(t, fx.calls.Load())
		})
	}
	var user model.User
	require.NoError(t, fx.db.First(&user, fx.user.Id).Error)
	assert.Equal(t, fx.user.Quota, user.Quota)
}

func TestChannelTPMFullRetryPreservesUpstreamError(t *testing.T) {
	fx := newNativeRelayErrorFixture(t)
	server := miniredis.RunT(t)
	now := time.Unix(1797996959, 0)
	server.SetTime(now)
	oldRedis, oldEnabled, oldCache, oldRetry := common.RDB, common.RedisEnabled, common.MemoryCacheEnabled, common.RetryTimes
	oldRanges := operation_setting.AutomaticRetryStatusCodeRanges
	common.RDB = redis.NewClient(&redis.Options{Addr: server.Addr()})
	common.RedisEnabled, common.MemoryCacheEnabled, common.RetryTimes = true, false, 1
	operation_setting.AutomaticRetryStatusCodeRanges = []operation_setting.StatusCodeRange{{Start: 429, End: 429}}
	t.Cleanup(func() {
		_ = common.RDB.Close()
		common.RDB, common.RedisEnabled, common.MemoryCacheEnabled, common.RetryTimes = oldRedis, oldEnabled, oldCache, oldRetry
		operation_setting.AutomaticRetryStatusCodeRanges = oldRanges
	})
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"tpm-fixture":0}`))
	const body = `{"model":"tpm-fixture","messages":[{"role":"user","content":"hello world"}]}`
	var input dto.GeneralOpenAIRequest
	require.NoError(t, common.UnmarshalJsonStr(body, &input))
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	common.SetContextKey(ctx, constant.ContextKeyOriginalModel, input.Model)
	tokens, err := service.CountRequestToken(ctx, input.GetTokenCountMeta(), &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAI})
	require.NoError(t, err)
	require.Positive(t, tokens)
	var ch model.Channel
	require.NoError(t, fx.db.First(&ch, fx.user.Id).Error)
	ch.Type, ch.Models, ch.Group = constant.ChannelTypeOpenAI, input.Model, "default"
	ch.TPMLimit = common.GetPointer(int64(tokens))
	validURL := ch.BaseURL
	ch.BaseURL = common.GetPointer("http://%zz")
	require.NoError(t, fx.db.Save(&ch).Error)
	require.NoError(t, ch.AddAbilities(fx.db))
	const path = "/v1/chat/completions"
	engine := gin.New()
	var attempts int
	engine.POST(path, func(c *gin.Context) {
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		common.SetContextKey(c, constant.ContextKeyTokenGroup, "default")
		common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
		common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only"})
		common.SetContextKey(c, constant.ContextKeyUserQuota, fx.user.Quota)
		common.SetContextKey(c, constant.ContextKeyTokenKey, fx.token.Key)
		common.SetContextKey(c, constant.ContextKeyUserId, fx.user.Id)
		common.SetContextKey(c, constant.ContextKeyTokenId, fx.token.Id)
	}, middleware.Distribute(), func(c *gin.Context) {
		Relay(c, types.RelayFormatOpenAI)
		attempts = service.RequestPolicy(c).Attempts
	})
	call := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		engine.ServeHTTP(rec, req)
		return rec
	}
	// URL construction fails after admission. The next call must fit in
	// the very same second without an extra upstream attempt.
	common.RetryTimes = 0
	rec := call()
	require.GreaterOrEqual(t, rec.Code, 400)
	require.NotEqual(t, http.StatusTooManyRequests, rec.Code)
	require.Zero(t, fx.calls.Load())
	require.Equal(t, 1, attempts)
	require.NoError(t, fx.db.Model(&ch).Update("base_url", validURL).Error)
	common.RetryTimes = 1
	rec = call()
	assert.Equal(t, 1, attempts)
	require.EqualValues(t, 1, fx.calls.Load())
	require.Equal(t, http.StatusTooManyRequests, rec.Code)
	assert.Equal(t, "RateLimitReached", gjson.Get(rec.Body.String(), "error.code").String())
	assert.Empty(t, rec.Header().Get("Retry-After"))

	server.SetTime(now.Add(21 * time.Second))
	rec = call()
	require.Equal(t, http.StatusTooManyRequests, rec.Code)
	assert.Zero(t, attempts)
	assert.EqualValues(t, 1, fx.calls.Load())
	assert.Equal(t, "tpm_limit_exceeded", gjson.Get(rec.Body.String(), "error.code").String())
	assert.Equal(t, "40", rec.Header().Get("Retry-After"))
}

func TestChannelTPMZeroRetriesBillsOnlyAdmittedChannel(t *testing.T) {
	fx := newNativeRelayErrorFixture(t)
	oldCache, oldRetry, oldConsume := common.MemoryCacheEnabled, common.RetryTimes, common.LogConsumeEnabled
	common.MemoryCacheEnabled, common.RetryTimes, common.LogConsumeEnabled = false, 0, true
	t.Cleanup(func() {
		common.MemoryCacheEnabled, common.RetryTimes, common.LogConsumeEnabled = oldCache, oldRetry, oldConsume
	})
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"tpm-fixture":0.01}`))
	var first model.Channel
	require.NoError(t, fx.db.First(&first, fx.user.Id).Error)
	var sent atomic.Int32
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent.Add(1)
		assert.Empty(t, r.Header.Get("OpenAI-Organization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"test","object":"chat.completion","model":"tpm-fixture","choices":[{"index":0,"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":1,"total_tokens":11}}`)
	}))
	t.Cleanup(backup.Close)
	for i, url := range []*string{first.BaseURL, &backup.URL} {
		ch := model.Channel{Id: i + 1, Type: constant.ChannelTypeOpenAI, Key: "fixture", BaseURL: url, Status: common.ChannelStatusEnabled, Group: "default", Models: "tpm-fixture", Priority: common.GetPointer(int64(2 - i))}
		if i == 0 {
			ch.TPMLimit = common.GetPointer(int64(1))
			ch.OpenAIOrganization = common.GetPointer("skipped")
		}
		require.NoError(t, fx.db.Create(&ch).Error)
		require.NoError(t, ch.AddAbilities(fx.db))
	}
	const path = "/v1/chat/completions"
	engine := gin.New()
	engine.POST(path, func(c *gin.Context) {
		c.Set(common.RequestIdKey, "tpm-billing")
		common.SetContextKey(c, constant.ContextKeyUserId, fx.user.Id)
		common.SetContextKey(c, constant.ContextKeyUserQuota, fx.user.Quota)
		common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only"})
		common.SetContextKey(c, constant.ContextKeyTokenId, fx.token.Id)
		common.SetContextKey(c, constant.ContextKeyTokenKey, fx.token.Key)
	}, middleware.Distribute(), func(c *gin.Context) {
		Relay(c, types.RelayFormatOpenAI)
		assert.Equal(t, []string{"2"}, c.GetStringSlice("use_channel"))
		assert.Equal(t, 1, service.RequestPolicy(c).Attempts)
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"tpm-fixture","messages":[{"role":"user","content":"hello world"}]}`))
	req.Header.Set("Content-Type", "application/json")
	engine.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Empty(t, rec.Header().Get("Retry-After"))
	assert.Zero(t, fx.calls.Load())
	assert.EqualValues(t, 1, sent.Load())
	var charges []model.Log
	require.NoError(t, fx.db.Where("request_id = ? AND type = ?", "tpm-billing", model.LogTypeConsume).Find(&charges).Error)
	require.Len(t, charges, 1)
	assert.Equal(t, 2, charges[0].ChannelId)
	assert.Equal(t, common.QuotaFromFloat(0.01*common.QuotaPerUnit), charges[0].Quota)
}
