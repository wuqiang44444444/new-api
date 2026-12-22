package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestAssetActionAdmission(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, i18n.Init())
	t.Cleanup(service.ResetContractEntityCacheForTest)
	user := model.User{Username: "action-user", AffCode: "owner", Group: "default", Status: common.UserStatusEnabled, Quota: 100, AuthVersion: 1}
	require.NoError(t, model.DB.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "actionfixture", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, ModelLimitsEnabled: true, ModelLimits: "allowed"}
	require.NoError(t, model.DB.Create(&token).Error)
	base := "http://127.0.0.1:0"
	ch := model.Channel{Name: "action-channel", Type: constant.ChannelTypeSeedanceLink, BaseURL: &base, Key: "fixture", Group: "default", Models: "allowed", Status: common.ChannelStatusEnabled}
	ch.SetOtherSettings(dto.ChannelOtherSettings{VideoUpstreamProtocol: dto.VideoUpstreamProtocolModelArkV3Volcengine})
	require.NoError(t, model.DB.Create(&ch).Error)
	contract, err := model.CreateCustomerContractEntity(model.CreateCustomerContractParams{
		UserId: user.Id, AdminUserId: user.Id, Name: "Asset scope", Enabled: true, Reason: "Verify action scope",
		Rules: []model.CustomerContractEntityRuleInput{{PublicModel: "allowed", RouteGroup: "default", ChannelId: ch.Id, RatioUnits: 80_000_000}},
	})
	require.NoError(t, err)
	bound := model.Token{UserId: user.Id, Key: "actionbound", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, ContractId: contract.Id}
	require.NoError(t, model.DB.Create(&bound).Error)
	engine := gin.New()
	engine.Use(middleware.RequestId())
	SetRelayRouter(engine)
	SetAssetRouter(engine)
	SetWebRouter(engine, WebAssets{BuildFS: webRouterTestAssets, IndexPage: []byte("dashboard")}, func(c *gin.Context) { c.Next() })
	home := httptest.NewRecorder()
	engine.ServeHTTP(home, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, "dashboard", home.Body.String())

	for _, credential := range []string{bound.Key, token.Key} {
		for _, path := range []string{"/v1/assets", "/v1/asset-groups"} {
			r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"other","name":"test","group_kind":"general"}`))
			r.Header.Set("Authorization", "Bearer "+credential)
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, r)
			require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
			assert.Equal(t, "token_model_forbidden", gjson.Get(w.Body.String(), "error.code").String())
		}
	}
	const create = "/?Action=CreateAssetGroup&Version=2024-01-01"
	const body = `{"Model":"allowed","Name":"test"}`
	t.Run("REST groups are scoped to the authenticated account", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/v1/asset-groups", strings.NewReader(`{"model":"allowed","group_kind":"general","name":"test"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+bound.Key)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, r)
		require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
		groupID := gjson.Get(w.Body.String(), "id").String()
		require.NotEmpty(t, groupID)

		r = httptest.NewRequest(http.MethodGet, "/v1/asset-groups/"+groupID+"?model=allowed", nil)
		r.Header.Set("Authorization", "Bearer "+token.Key)
		w = httptest.NewRecorder()
		engine.ServeHTTP(w, r)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.Equal(t, groupID, gjson.Get(w.Body.String(), "id").String())
		assert.False(t, gjson.Get(w.Body.String(), "ResponseMetadata").Exists())

		other := model.User{Username: "action-other", AffCode: "other", Group: "default", Status: common.UserStatusEnabled, Quota: 100, AuthVersion: 1}
		require.NoError(t, model.DB.Create(&other).Error)
		otherKey := model.Token{UserId: other.Id, Key: "otheractionfixture", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}
		require.NoError(t, model.DB.Create(&otherKey).Error)
		r = httptest.NewRequest(http.MethodGet, "/v1/asset-groups/"+groupID+"?model=allowed", nil)
		r.Header.Set("Authorization", "Bearer "+otherKey.Key)
		w = httptest.NewRecorder()
		engine.ServeHTTP(w, r)
		require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
		assert.Equal(t, "asset_not_found", gjson.Get(w.Body.String(), "error.code").String())
		assert.NotContains(t, w.Body.String(), groupID)
		for _, tc := range []struct {
			key, query    string
			status, total int
		}{
			{token.Key, "model=allowed", 200, 1}, {bound.Key, "model=allowed&name=est&group_kind=general&page_size=1", 200, 1},
			{otherKey.Key, "model=allowed", 200, 0}, {token.Key, "model=allowed&page_size=101", 400, 0}, {token.Key, "model=allowed&user_id=1", 400, 0}, {token.Key, "model=other", 403, 0},
		} {
			r = httptest.NewRequest(http.MethodGet, "/v1/asset-groups?"+tc.query, nil)
			r.Header.Set("Authorization", "Bearer "+tc.key)
			w = httptest.NewRecorder()
			engine.ServeHTTP(w, r)
			require.Equal(t, tc.status, w.Code, w.Body.String())
			if tc.status == 200 {
				assert.EqualValues(t, tc.total, gjson.Get(w.Body.String(), "total").Int())
				assert.Len(t, gjson.Get(w.Body.String(), "data").Array(), tc.total)
				assert.NotContains(t, w.Body.String(), "user_id")
				if tc.total == 1 {
					assert.Equal(t, groupID, gjson.Get(w.Body.String(), "data.0.id").String())
				}
			}
		}
		require.NoError(t, model.CreateFunCloudHostedAsset(&model.FunCloudHostedAsset{ID: "fhas_local", UserID: user.Id, Name: "sample", GroupID: groupID, MediaType: "image", ObjectKey: "storage-private", Status: "ready"}))
		for _, tc := range []struct {
			key, query    string
			status, total int
		}{
			{token.Key, "model=allowed", 200, 1}, {bound.Key, "model=allowed&page_size=1&media_type=image&name=amp&asset_group_id=" + groupID, 200, 1},
			{otherKey.Key, "model=allowed", 200, 0}, {token.Key, "model=allowed&page=0", 400, 0}, {token.Key, "model=allowed&user_id=1", 400, 0}, {token.Key, "model=other", 403, 0},
		} {
			r = httptest.NewRequest(http.MethodGet, "/v1/assets?"+tc.query, nil)
			r.Header.Set("Authorization", "Bearer "+tc.key)
			w = httptest.NewRecorder()
			engine.ServeHTTP(w, r)
			require.Equal(t, tc.status, w.Code, w.Body.String())
			if tc.status == 200 {
				assert.EqualValues(t, tc.total, gjson.Get(w.Body.String(), "total").Int())
				assert.Len(t, gjson.Get(w.Body.String(), "data").Array(), tc.total)
				assert.NotContains(t, w.Body.String(), "storage-private")
				assert.NotContains(t, w.Body.String(), "user_id")
				if tc.total == 1 {
					assert.Equal(t, "asset://fhas_local", gjson.Get(w.Body.String(), "data.0.reference").String())
				}
			}
		}
	})
	for _, tc := range []struct {
		name, path, key, header, body string
		status                        int
		code                          string
	}{
		{"authentication", create, "", "", body, 401, ""},
		{"no upstream asset fallback", "/?Action=CreateAsset&Version=2024-01-01", token.Key, "", `{"Model":"allowed","Name":"sample","AssetType":"Image","URL":"https://1.1.1.1/p.jpg"}`, 422, "unsupported_asset_operation"},
		{"no upstream fallback", create, bound.Key, "", body, 422, "unsupported_asset_operation"},
		{"no hosted lookup", "/?Action=GetAssetGroup&Version=2024-01-01", token.Key, "", `{"Model":"allowed","Id":"existing"}`, 422, "unsupported_asset_operation"},
		{"missing model", create, token.Key, "", `{"Name":"test"}`, 400, "invalid_request"},
		{"header alone", create, token.Key, "allowed", `{"Name":"test"}`, 400, "invalid_request"},
		{"blank model", create, token.Key, "", `{"Model":"  ","Name":"test"}`, 400, "invalid_request"},
		{"null model", create, token.Key, "", `{"Model":null,"Name":"test"}`, 400, "invalid_request"},
		{"multiple models", create, token.Key, "", `{"Model":"allowed,other","Name":"test"}`, 400, "invalid_request"},
		{"duplicate model", create, token.Key, "", `{"Model":"allowed","Model":"other","Name":"test"}`, 400, "invalid_request"},
		{"mixed case keys", create, token.Key, "", `{"Model":"allowed","model":"other","Name":"test"}`, 400, "invalid_request"},
		{"token scope ignores header", create, token.Key, "allowed", `{"Model":"other","Name":"test"}`, 403, "token_model_forbidden"},
		{"contract scope", create, bound.Key, "", `{"Model":"other","Name":"test"}`, 403, "token_model_forbidden"},
		{"unknown action", "/?Action=DeleteAssetGroup&Version=2024-01-01", token.Key, "", body, 400, "invalid_request"},
		{"invalid version", "/?Action=GetAsset&Version=2025-01-01", token.Key, "", body, 400, "invalid_request"},
		{"repeated action", create + "&Action=GetAsset", token.Key, "", body, 400, "invalid_request"},
		{"query override", create + "&model=other", token.Key, "", body, 400, "invalid_request"},
		{"private project", create, token.Key, "", `{"Model":"allowed","Name":"test","ProjectName":"private"}`, 400, "invalid_request"},
		{"unsupported group", create, token.Key, "", `{"Model":"allowed","Name":"test","GroupType":"RealPerson"}`, 400, "invalid_request"},
		{"bad json", create, token.Key, "", `{"Model":"allowed","Name":"test",}`, 400, "invalid_request"},
		{"null group", "/?Action=CreateAsset&Version=2024-01-01", token.Key, "", `{"Model":"allowed","Name":"x","AssetType":"Image","URL":"https://1.1.1.1/x","GroupId":null}`, 400, "invalid_request"},
		{"duplicate group", "/?Action=CreateAsset&Version=2024-01-01", token.Key, "", `{"Model":"allowed","GroupId":"a","GroupId":"","Name":"x","AssetType":"Image","URL":"https://1.1.1.1/x"}`, 400, "invalid_request"},
		{"reserved name", create, bound.Key, "", `{"Model":"allowed","Name":"aigctokenaigeneral"}`, 400, "reserved_asset_group_name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			r.Header.Set("Content-Type", "application/json")
			if tc.key != "" {
				r.Header.Set("Authorization", "Bearer "+tc.key)
			}
			if tc.header != "" {
				r.Header.Set("X-Model", tc.header)
			}
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, r)
			require.Equal(t, tc.status, w.Code, w.Body.String())
			result := gjson.Parse(w.Body.String())
			assert.Equal(t, w.Header().Get(common.RequestIdKey), result.Get("ResponseMetadata.RequestId").String())
			assert.False(t, result.Get("Result").Exists())
			assert.NotEmpty(t, result.Get("ResponseMetadata.Error.Message").String())
			if tc.code != "" {
				assert.Equal(t, tc.code, result.Get("ResponseMetadata.Error.Code").String(), w.Body.String())
			}
		})
	}
}
