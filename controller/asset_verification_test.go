package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestJDVerificationToVideo(t *testing.T) {
	require.NoError(t, i18n.Init())
	fx := seedanceDraftFixture(t, dto.VideoUpstreamProtocolJDCloudModelArkV3, "sdan-2.5-ry")
	var calls, lookups atomic.Int32
	ch := jdImageChannel(t, fx, dto.AssetUpstreamProtocolJDCloud, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, "POST", r.Method)
		if r.URL.Path == "/v1/task/contents/generations/tasks" {
			assert.Empty(t, r.URL.RawQuery)
			var video struct {
				Content []common.RawMessage `json:"content"`
			}
			if assert.NoError(t, common.DecodeJson(r.Body, &video)) && assert.NotEmpty(t, video.Content) {
				assert.JSONEq(t, `{"type":"image_url","role":"reference_image","image_url":{"url":"asset://photo"}}`, string(video.Content[0]))
			}
			fmt.Fprint(w, `{"id":"mock-video"}`)
			return
		}
		assert.Equal(t, "provider=ry", r.URL.RawQuery)
		var body map[string]string
		if !assert.NoError(t, common.DecodeJson(r.Body, &body)) {
			return
		}
		assert.Equal(t, "studio", body["ProjectName"])
		switch r.URL.Path {
		case "/v1/asset/CreateVisualValidateSession":
			assert.Equal(t, "https://client.example/return", body["CallbackURL"])
			assert.Len(t, body, 2)
			fmt.Fprint(w, `{"Result":{"BytedToken":"sample","H5Link":"https://verify.example/start"}}`)
		case "/v1/asset/GetVisualValidateResult":
			assert.Equal(t, "sample", body["BytedToken"])
			switch lookups.Add(1) {
			case 1:
				w.WriteHeader(400)
				fmt.Fprint(w, `{"result":null,"error":{"code":400,"status":"FAILED_RESPONSE","message":"private NotFound.sample: The specified Example Visual Face token is not found."}}`)
				return
			case 2:
				fmt.Fprint(w, `{"ResponseMetadata":{"Action":"GetVisualValidateResult"},"Result":{"GroupId":""}}`)
				return
			case 3:
				fmt.Fprint(w, `{"ResponseMetadata":{"Action":"GetVisualValidateResult"},"Result":{"GroupId":"","Status":"Active"}}`)
				return
			}
			fmt.Fprint(w, `{"Result":{"GroupId":"person"}}`)
		case "/v1/asset/CreateAsset":
			assert.Equal(t, "person", body["GroupId"])
			assert.Equal(t, "Image", body["AssetType"])
			assert.NotContains(t, body, "Moderation")
			fmt.Fprint(w, `{"Result":{"Id":"photo"}}`)
		case "/v1/asset/GetAsset":
			assert.Equal(t, "photo", body["Id"])
			fmt.Fprint(w, `{"Result":{"Id":"photo","Status":"Active","URL":"private"}}`)
		default:
			t.Error("unexpected upstream operation")
		}
	})
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		c.Set("id", fx.userID)
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{Language: "zh-CN"})
	})
	engine.POST("/v1/asset-groups", CreateAssetGroup)
	engine.GET("/v1/asset-groups/:group_id", GetAssetGroup)
	engine.POST("/v1/assets", CreateAsset)
	engine.GET("/v1/assets/:asset_id", GetAsset)
	request := func(path, body string, status int) string {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		require.Equal(t, status, rec.Code, rec.Body.String())
		assert.NotContains(t, rec.Body.String(), "private")
		assert.NotContains(t, rec.Body.String(), "Visual Face")
		return rec.Body.String()
	}
	const group = `{"name":"me","group_kind":"real_person","model":"customer-video"}`
	const lookup = "/v1/asset-groups/sample?model=customer-video&verification_session=true"
	const photo = `{"name":"portrait","model":"customer-video","asset_kind":"real_person","asset_group_id":"person","media_type":"image","source":{"type":"url","url":"https://1.1.1.1/p.jpg"}}`
	assert.Contains(t, request("/v1/asset-groups", group, 422), "unsupported_asset_operation")
	request(lookup, "", 422)
	assert.Contains(t, request("/v1/assets", photo, 422), "unsupported_asset_type")
	settings := ch.GetOtherSettings()
	settings.AssetProvider = "ry"
	settings.AssetVerificationMode = dto.AssetVerificationH5Redirect
	ch.SetOtherSettings(settings)
	require.NoError(t, fx.db.Save(ch).Error)
	request("/v1/asset-groups", group, 400)
	request("/v1/asset-groups", strings.TrimSuffix(group, "}")+`,"redirect_url":"http://client.example"}`, 400)
	request("/v1/assets", strings.Replace(photo, `"image"`, `"video"`, 1), 422)
	request("/v1/assets", strings.Replace(photo, `"asset_group_id":"person"`, `"asset_group_id":" "`, 1), 400)
	assert.Zero(t, calls.Load())
	created := request("/v1/asset-groups", strings.TrimSuffix(group, "}")+`,"redirect_url":"https://client.example/return"}`, 201)
	assert.JSONEq(t, `{"object":"asset_group_verification","id":"sample","model":"customer-video","status":"processing","verification_url":"https://verify.example/start"}`, created)
	for range 2 {
		early := request(lookup, "", 400)
		assert.Contains(t, early, "verification_session_unavailable")
		assert.Contains(t, early, "保留原会话")
		assert.NotContains(t, early, "group_id")
	}
	assert.Contains(t, request(lookup, "", 502), "asset_upstream_error")
	assert.JSONEq(t, `{"object":"asset_group_verification","id":"sample","model":"customer-video","status":"ready","group_id":"person"}`, request(lookup, "", 200))
	assert.Contains(t, request("/v1/assets", photo, 201), `"status":"processing"`)
	assert.Contains(t, request("/v1/assets/photo?model=customer-video", "", 200), `"reference":"asset://photo"`)
	var count int64
	require.NoError(t, fx.db.Model(&model.TaskCreateAttempt{}).Count(&count).Error)
	assert.Zero(t, count)
	settings.AssetVerificationMode = dto.AssetVerificationNone
	ch.SetOtherSettings(settings)
	require.NoError(t, fx.db.Save(ch).Error)
	request(lookup, "", 422)
	assert.Contains(t, request("/v1/assets/photo?model=customer-video", "", 200), "asset://photo")
	video := jdVideoRequest(fx, http.MethodPost, jdVideoTasks, `{"model":"customer-video","duration":4,"content":[{"type":"image_url","role":"reference_image","image_url":{"url":"asset://photo"}},{"type":"text","text":"walk"}]}`)
	require.Equal(t, 200, video.Code, video.Body.String())
	assert.EqualValues(t, 9, calls.Load())
}

func TestCopyChannelClearsAssetVerification(t *testing.T) {
	db := setupAssetTenantControllerTestDB(t)
	seedPublishedSeedanceControllerArtifact(t)
	ch := model.Channel{Type: constant.ChannelTypeSeedanceLink, Name: "portrait", Models: "customer", Key: "fixture", BaseURL: common.GetPointer("https://fixture.example"), Group: "default"}
	ch.SetOtherSettings(dto.ChannelOtherSettings{VideoUpstreamProtocol: dto.VideoUpstreamProtocolJDCloudModelArkV3, AssetUpstreamProtocol: dto.AssetUpstreamProtocolJDCloud, AssetProvider: "new", AssetMinURLTTLSeconds: 3600, AssetVerificationMode: dto.AssetVerificationH5Redirect})
	ch.BaseURL = common.GetPointer(seedanceGroupTestServer(t))
	require.NoError(t, db.Create(&ch).Error)
	require.NoError(t, db.Create(&model.ChannelDefaultAssetGroup{ChannelID: ch.Id, ProviderGroupID: "source-binding"}).Error)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(ch.Id)}}
	c.Set("id", 1)
	c.Set("role", common.RoleRootUser)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/channel/copy", nil)
	CopyChannel(c)
	var clone model.Channel
	require.NoError(t, db.Where("name = ?", ch.Name+"_copy").First(&clone).Error, rec.Body.String())
	assert.Empty(t, clone.GetOtherSettings().AssetVerificationMode)
	assert.Equal(t, "new", clone.GetOtherSettings().AssetProvider)
	assert.Equal(t, common.ChannelStatusManuallyDisabled, clone.Status)
	source, err := ch.DefaultAssetGroup(t.Context())
	require.NoError(t, err)
	require.NotNil(t, source)
	assert.Equal(t, "source-binding", source.ProviderGroupID)
	copied, err := clone.DefaultAssetGroup(t.Context())
	require.NoError(t, err)
	require.NotNil(t, copied)
	assert.Equal(t, "prepared-group", copied.ProviderGroupID)
}

func TestVerificationPublicErrors(t *testing.T) {
	require.NoError(t, i18n.Init())
	fx := seedanceDraftFixture(t, dto.VideoUpstreamProtocolJDCloudModelArkV3, "sdan-2.5-ry")
	var calls atomic.Int32
	ch := jdImageChannel(t, fx, dto.AssetUpstreamProtocolJDCloud, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Private-Header", "private")
		var body map[string]string
		if !assert.NoError(t, common.DecodeJson(r.Body, &body)) {
			return
		}
		switch body["BytedToken"] {
		case "expired":
			w.WriteHeader(400)
			fmt.Fprint(w, `{"ResponseMetadata":{"Error":{"Code":"C400999","Message":"private"}}}`)
		case "missing":
			w.WriteHeader(404)
		case "unknown":
			w.WriteHeader(400)
			fmt.Fprint(w, `{"ResponseMetadata":{"Error":{"Code":"Unknown"}}}`)
		case "limit":
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(429)
			fmt.Fprint(w, "private")
		case "broken":
			fmt.Fprint(w, `{"Result":{"GroupId":"  "}}`)
		case "conflict":
			fmt.Fprint(w, `{"Result":{"GroupId":"g","Status":"Failed"}}`)
		case "mismatch":
			fmt.Fprint(w, `{"Result":{"GroupId":"g","BytedToken":"different-session"}}`)
		case "pending":
			fmt.Fprint(w, `{"Result":{"Status":"Processing"}}`)
		case "failed":
			fmt.Fprint(w, `{"Result":{"Status":"Failed"}}`)
		}
	})
	settings := ch.GetOtherSettings()
	settings.AssetProvider = "nexus"
	settings.AssetVerificationMode = dto.AssetVerificationH5NoRedirect
	ch.SetOtherSettings(settings)
	require.NoError(t, fx.db.Save(ch).Error)
	for i, tc := range []struct {
		id          string
		status      int
		code, retry string
	}{
		{"expired", 400, "verification_session_unavailable", ""},
		{"limit", 429, "rate_limit_exceeded", "7"},
		{"unknown", 502, "asset_upstream_error", ""},
		{"missing", 502, "asset_upstream_error", ""},
		{"broken", 502, "asset_upstream_error", ""},
		{"conflict", 502, "asset_upstream_error", ""},
		{"mismatch", 502, "asset_upstream_error", ""},
		{"pending", 200, `"status":"processing"`, ""},
		{"failed", 200, `"status":"failed"`, ""},
	} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Set("id", fx.userID)
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{Language: "zh-CN"})
		c.Params = gin.Params{{Key: "group_id", Value: tc.id}}
		c.Request = httptest.NewRequest("GET", "/v1/asset-groups/"+tc.id+"?model=customer-video&verification_session=true", nil)
		GetAssetGroup(c)
		require.Equal(t, tc.status, rec.Code)
		assert.Contains(t, rec.Body.String(), tc.code)
		assert.NotContains(t, rec.Body.String(), "private")
		assert.NotContains(t, rec.Body.String(), "group_id")
		assert.NotContains(t, rec.Body.String(), "C400999")
		assert.NotContains(t, rec.Body.String(), "different-session")
		assert.Empty(t, rec.Header().Get("Private-Header"))
		assert.Equal(t, tc.retry, rec.Header().Get("Retry-After"))
		assert.EqualValues(t, i+1, calls.Load())
	}
}
