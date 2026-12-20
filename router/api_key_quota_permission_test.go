package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAPIKeyQuotaPermissionAcrossBillingRoutes(t *testing.T) {
	setupRelayRouterTestDB(t)
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, model.InitLogDB())
	user := model.User{Username: "quota-fixture", Status: common.UserStatusEnabled, Role: common.RoleCommonUser,
		Group: "default", Quota: 6 * int(common.QuotaPerUnit), UsedQuota: 2 * int(common.QuotaPerUnit)}
	require.NoError(t, model.DB.Create(&user).Error)
	key := model.Token{UserId: user.Id, Key: "accountquotafixture", Status: common.TokenStatusEnabled,
		ExpiredTime: -1, RemainQuota: int(common.QuotaPerUnit), UsedQuota: int(common.QuotaPerUnit) / 2,
		AllowUserQuotaQuery: true}
	require.NoError(t, model.DB.Create(&key).Error)
	previousRedis, previousClient := common.RedisEnabled, common.RDB
	cache := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: cache.Addr()})
	common.RedisEnabled, common.RDB = true, client
	t.Cleanup(func() {
		common.RedisEnabled, common.RDB = previousRedis, previousClient
		require.NoError(t, client.Close())
	})
	_, err := model.GetTokenByKey(key.Key, false)
	require.NoError(t, err)
	display := operation_setting.GetGeneralSetting()
	previousDisplay, previousTokenStats := display.QuotaDisplayType, common.DisplayTokenStatEnabled
	display.QuotaDisplayType = operation_setting.QuotaDisplayTypeUSD
	t.Cleanup(func() {
		display.QuotaDisplayType, common.DisplayTokenStatEnabled = previousDisplay, previousTokenStats
	})
	engine := gin.New()
	SetApiRouter(engine)
	SetDashboardRouter(engine)
	get := func(path string, status int) map[string]any {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.Header.Set("Authorization", "Bearer sk-"+key.Key)
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, request)
		require.Equal(t, status, recorder.Code, "%s: %s", path, recorder.Body.String())
		var response map[string]any
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
		return response
	}
	const wallet, tokenUsage = "/api/user/balance", "/api/usage/token/"
	for _, allowed := range []bool{true, false, true} {
		// Model an authorization change committed while the old Redis snapshot survives.
		require.NoError(t, model.DB.Model(&key).Update("allow_user_quota_query", allowed).Error)
		cached, err := model.GetTokenByKey(key.Key, false)
		require.NoError(t, err)
		require.True(t, cached.AllowUserQuotaQuery)
		usage := get(tokenUsage, http.StatusOK)["data"].(map[string]any)
		assert.EqualValues(t, key.UsedQuota, usage["total_used"])
		if allowed {
			assert.Contains(t, usage, "user_quota")
			assert.EqualValues(t, 6, get(wallet, http.StatusOK)["data"].(map[string]any)["balance"])
		} else {
			assert.NotContains(t, usage, "user_quota")
			denied := get(wallet, http.StatusForbidden)
			assert.Equal(t, "API_KEY_USER_QUOTA_QUERY_DISABLED", denied["code"])
			assert.NotContains(t, denied, "data")
		}
		for _, prefix := range []string{"/dashboard/billing", "/v1/dashboard/billing"} {
			common.DisplayTokenStatEnabled = false
			if allowed {
				assert.EqualValues(t, 8, get(prefix+"/subscription", http.StatusOK)["hard_limit_usd"])
				assert.EqualValues(t, 200, get(prefix+"/usage", http.StatusOK)["total_usage"])
			} else {
				for _, endpoint := range []string{"/subscription", "/usage"} {
					denied := get(prefix+endpoint, http.StatusForbidden)
					assert.Equal(t, "API_KEY_USER_QUOTA_QUERY_DISABLED", denied["error"].(map[string]any)["code"])
					assert.NotContains(t, denied, "hard_limit_usd")
					assert.NotContains(t, denied, "total_usage")
				}
			}
			common.DisplayTokenStatEnabled = true
			assert.EqualValues(t, 1.5, get(prefix+"/subscription", http.StatusOK)["hard_limit_usd"])
			assert.EqualValues(t, 50, get(prefix+"/usage", http.StatusOK)["total_usage"])
		}
	}
}
