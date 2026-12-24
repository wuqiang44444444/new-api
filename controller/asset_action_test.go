package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupUpstreamAssetOwner(t *testing.T, db *gorm.DB, channelID, userID int, ids ...string) string {
	t.Helper()
	require.NoError(t, db.AutoMigrate(&model.ChannelAssetScopeIdentity{}, &model.UpstreamAsset{}, &model.UpstreamAssetGroup{}, &model.ChannelDefaultAssetGroup{}))
	require.NoError(t, db.Create(&model.ChannelAssetScopeIdentity{ChannelID: channelID, Identity: common.GetUUID()}).Error)
	scope, err := model.ChannelAssetReuseScope(channelID)
	require.NoError(t, err)
	for _, id := range ids {
		require.NoError(t, model.RecordUpstreamAsset(userID, scope, model.AssetSummary{ID: id, Name: "sample", MediaType: "image", Status: "processing"}))
	}
	return scope
}

func TestAssetActionJDCloud(t *testing.T) {
	fx := seedanceDraftFixture(t, dto.VideoUpstreamProtocolJDCloudModelArkV3, "sdan-2.5-tdapi")
	var calls []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "provider=tdapi", r.URL.RawQuery)
		assert.Empty(t, r.Header.Get("X-Model"))
		var body map[string]string
		if !assert.NoError(t, common.DecodeJson(r.Body, &body)) {
			return
		}
		assert.NotContains(t, body, "Model")
		calls = append(calls, r.URL.Path)
		switch r.URL.Path {
		case "/v1/asset/CreateAssetGroup":
			assert.Equal(t, map[string]string{"Name": "demo", "Description": "test", "GroupType": "AIGC"}, body)
			fmt.Fprint(w, `{"Result":{"Id":" group "}}`)
		case "/v1/asset/GetAssetGroup":
			assert.Equal(t, map[string]string{"Id": " group "}, body)
			fmt.Fprint(w, `{"Result":{"Id":" group ","ProjectName":"private","CreateTime":"2026-12-01T08:02:03+08:00","UpdateTime":"2026-12-05T10:00:00.123456Z"}}`)
		case "/v1/asset/CreateAsset":
			assert.Equal(t, map[string]string{"Name": "test", "AssetType": "Image", "GroupId": " group ", "URL": "https://1.1.1.1/first.png"}, body)
			fmt.Fprint(w, `{"Result":{"Id":"created","CreateTime":123,"UpdateTime":false}}`)
		case "/v1/asset/GetAsset":
			switch body["Id"] {
			case "created":
				fmt.Fprint(w, `{"Result":{"Id":"activated","Status":"Active","GroupId":" group ","URL":"private","ProjectName":"private","CreateTime":"2026-12-04T09:00:00Z","UpdateTime":"2026-12-05T10:00:00.123456Z","LastInferenceTime":"2026-12-05T10:30:00Z"}}`)
			case "pending":
				fmt.Fprint(w, `{"Result":{"Id":"pending","Status":"Processing"}}`)
			case "failed":
				fmt.Fprint(w, `{"Result":{"Id":"failed","Status":"Failed","ErrorCode":"private","ErrorMessage":"private"}}`)
			default:
				t.Error("unexpected lookup")
			}
		default:
			t.Errorf("unexpected call %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	var ch model.Channel
	require.NoError(t, fx.db.First(&ch, fx.channelID).Error)
	ch.BaseURL = &upstream.URL
	ch.SetOtherSettings(dto.ChannelOtherSettings{VideoUpstreamProtocol: dto.VideoUpstreamProtocolJDCloudModelArkV3, AssetUpstreamProtocol: dto.AssetUpstreamProtocolJDCloud, AssetMinURLTTLSeconds: 60, AssetProvider: "tdapi"})
	require.NoError(t, fx.db.Save(&ch).Error)
	scope := setupUpstreamAssetOwner(t, fx.db, ch.Id, fx.userID, "pending", "failed")
	engine := gin.New()
	engine.Use(middleware.BodyStorageCleanup(), func(c *gin.Context) {
		c.Set("id", fx.userID)
		c.Set(common.RequestIdKey, "local-id")
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	})
	engine.POST("/", AssetActionResponse, AssetAction)
	for _, tc := range []struct{ action, body, result string }{
		{"CreateAssetGroup", `{"Model":"customer-video","Name":"demo","Description":"test","GroupType":"AIGC"}`, `{"Id":" group "}`},
		{"GetAssetGroup", `{"Model":"customer-video","Id":" group "}`, `{"Id":" group ","Name":"demo","Description":"test","ProjectName":"default","GroupType":"AIGC","CreateTime":"2026-12-01T00:02:03Z","UpdateTime":"2026-12-05T10:00:00.123456Z"}`},
		{"CreateAsset", `{"Model":"customer-video","Name":"test","AssetType":"Image","GroupId":" group ","URL":"https://1.1.1.1/first.png"}`, `{"Id":"created"}`},
		{"GetAsset", `{"Model":"customer-video","Id":"created"}`, `{"Id":"activated","Name":"test","AssetType":"Image","ProjectName":"default","CreateTime":"2026-12-04T09:00:00Z","UpdateTime":"2026-12-05T10:00:00.123456Z","LastInferenceTime":"2026-12-05T10:30:00Z","GroupId":" group ","Status":"Active","Reference":"asset://activated"}`},
		{"GetAsset", `{"Model":"customer-video","Id":"pending"}`, `{"Id":"pending","Name":"sample","AssetType":"Image","ProjectName":"default","Status":"Processing"}`},
		{"GetAsset", `{"Model":"customer-video","Id":"failed"}`, `{"Id":"failed","Name":"sample","AssetType":"Image","ProjectName":"default","Status":"Failed","Error":{"Code":"upstream_asset_failed","Message":"asset operation failed"}}`},
	} {
		req := httptest.NewRequest(http.MethodPost, "/?Action="+tc.action+"&Version=2024-01-01", strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		engine.ServeHTTP(res, req)
		require.Equal(t, http.StatusOK, res.Code, res.Body.String())
		assert.JSONEq(t, fmt.Sprintf(`{"ResponseMetadata":{"RequestId":"local-id","Action":%q,"Version":"2024-01-01"},"Result":%s}`, tc.action, tc.result), res.Body.String())
	}
	for _, op := range []struct{ action, body string }{
		{"UpdateAsset", `{"Model":"customer-video","Id":"created","Name":"test"}`},
		{"DeleteAsset", `{"Model":"customer-video","Id":"created"}`},
	} {
		res := httptest.NewRecorder()
		engine.ServeHTTP(res, httptest.NewRequest("POST", "/?Action="+op.action+"&Version=2024-01-01", strings.NewReader(op.body)))
		require.Equal(t, 422, res.Code, res.Body.String())
		assert.Contains(t, res.Body.String(), "unsupported_asset_operation")
	}
	assert.Equal(t, []string{
		"/v1/asset/CreateAssetGroup", "/v1/asset/GetAssetGroup", "/v1/asset/CreateAsset",
		"/v1/asset/GetAsset", "/v1/asset/GetAsset", "/v1/asset/GetAsset",
	}, calls)
	list := httptest.NewRecorder()
	engine.ServeHTTP(list, httptest.NewRequest("POST", "/?Action=ListAssets&Version=2024-01-01", strings.NewReader(`{"Model":"customer-video","Status":"Active"}`)))
	require.Equal(t, 200, list.Code)
	assert.Contains(t, list.Body.String(), `"Id":"created"`)
	assert.NotContains(t, list.Body.String(), "activated")
	assert.NotContains(t, list.Body.String(), `"URL"`)
	assert.Contains(t, list.Body.String(), `"CreateTime":"2026-12-04T09:00:00Z"`)
	assert.Contains(t, list.Body.String(), `"UpdateTime":"2026-12-05T10:00:00.123456Z"`)
	assert.Contains(t, list.Body.String(), `"LastInferenceTime":"2026-12-05T10:30:00Z"`)
	groups := httptest.NewRecorder()
	engine.ServeHTTP(groups, httptest.NewRequest("POST", "/?Action=ListAssetGroups&Version=2024-01-01", strings.NewReader(`{"Model":"customer-video"}`)))
	require.Equal(t, http.StatusOK, groups.Code)
	assert.Contains(t, groups.Body.String(), `"CreateTime":"2026-12-01T00:02:03Z"`)
	assert.Contains(t, groups.Body.String(), `"UpdateTime":"2026-12-05T10:00:00.123456Z"`)
	assert.NotContains(t, groups.Body.String(), "private")
	lookup := func(id string, status int) {
		t.Helper()
		res := httptest.NewRecorder()
		engine.ServeHTTP(res, httptest.NewRequest("POST", "/?Action=GetAsset&Version=2024-01-01", strings.NewReader(fmt.Sprintf(`{"Model":"customer-video","Id":%q}`, id))))
		require.Equal(t, status, res.Code)
		assert.NotContains(t, res.Body.String(), "activated")
		assert.NotContains(t, res.Body.String(), "Reference")
	}
	lookup("activated", 404)
	require.Error(t, model.RecordUpstreamAsset(fx.userID+1, scope, model.AssetSummary{ID: "activated", Status: "ready"}))
	require.NoError(t, model.RefreshUpstreamAsset(fx.userID, scope, "created", "", "deleted"))
	lookup("created", 404)
	lookup("activated", 404)
}

func TestAssetActionMutationsDoNotCrossLibraries(t *testing.T) {
	fx := seedanceDraftFixture(t, dto.VideoUpstreamProtocolMoxingModelArkV1, "test-model")
	require.NoError(t, fx.db.AutoMigrate(&model.FunCloudHostedAsset{}))
	const id = "fhas_existing"
	require.NoError(t, model.CreateFunCloudHostedAsset(&model.FunCloudHostedAsset{ID: id, UserID: fx.userID, Model: "customer-video", ObjectKey: "test/image", Status: model.FunCloudHostedAssetStatusReady}))
	var calls []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.URL.Path)
		assert.Equal(t, http.MethodPost, r.Method)
		var body map[string]string
		if !assert.NoError(t, common.DecodeJson(r.Body, &body)) {
			return
		}
		assert.NotContains(t, body, "Model")
		if strings.HasSuffix(r.URL.Path, "/update") {
			assert.Equal(t, "renamed", body["Name"])
		}
		fmt.Fprint(w, `{"Result":{}}`)
	}))
	defer upstream.Close()
	var ch model.Channel
	require.NoError(t, fx.db.First(&ch, fx.channelID).Error)
	ch.BaseURL = &upstream.URL
	ch.SetOtherSettings(dto.ChannelOtherSettings{VideoUpstreamProtocol: dto.VideoUpstreamProtocolMoxingModelArkV1, AssetUpstreamProtocol: dto.AssetUpstreamProtocolMoxingVolcAssetsV1, AssetMinURLTTLSeconds: 60})
	require.NoError(t, fx.db.Save(&ch).Error)
	setupUpstreamAssetOwner(t, fx.db, ch.Id, fx.userID, id)
	engine := jdAssetTestRouter(fx.userID)
	engine.DELETE("/v1/assets/:asset_id", DeleteAsset)
	engine.PATCH("/v1/assets/:asset_id", UpdateAsset)
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{"POST", "/?Action=UpdateAsset&Version=2024-01-01", `{"Id":"fhas_existing","Model":"customer-video","Name":"renamed"}`, 200},
		{"POST", "/?Action=DeleteAsset&Version=2024-01-01", `{"Id":"fhas_existing","Model":"customer-video"}`, 200},
		{"GET", "/v1/asset-groups/session?model=customer-video&verification_session=true", "", 422},
		{"PATCH", "/v1/assets/fhas_existing", `{"model":"customer-video","name":"new"}`, 422},
		{"DELETE", "/v1/assets/not-local?model=customer-video", "", 404},
		{"DELETE", "/v1/assets/fhas_existing?model=customer-video", "", 204},
	} {
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)))
		require.Equal(t, tc.status, w.Code, tc.path+" "+w.Body.String())
		if tc.status == 200 {
			var response struct{ Result map[string]string }
			require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
			if strings.Contains(tc.path, "Action=UpdateAsset") {
				assert.Equal(t, map[string]string{"Id": id}, response.Result)
			} else {
				assert.Equal(t, map[string]string{}, response.Result)
			}
		}
		record, err := model.GetFunCloudHostedAsset(fx.userID, id)
		require.NoError(t, err)
		if tc.status == 204 {
			assert.Nil(t, record)
		} else {
			require.NotNil(t, record)
		}
	}
	assert.Equal(t, []string{"/v1/volc/assets/fhas_existing/update", "/v1/volc/assets/fhas_existing/delete"}, calls)
}
