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
	"github.com/tidwall/gjson"
)

func TestJDVerificationToVideo(t *testing.T) {
	require.NoError(t, i18n.Init())
	fx := seedanceDraftFixture(t, dto.VideoUpstreamProtocolJDCloudModelArkV3, "sdan-2.5-ry")
	setupUpstreamAssetOwner(t, fx.db, fx.channelID, fx.userID)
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
	engine.POST("/", AssetActionResponse, AssetAction)
	request := func(action, body string, status int) string {
		t.Helper()
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/?Action="+action+"&Version=2024-01-01", strings.NewReader(body)))
		require.Equal(t, status, rec.Code, rec.Body.String())
		assert.NotContains(t, rec.Body.String(), "private")
		assert.NotContains(t, rec.Body.String(), "Visual Face")
		return rec.Body.String()
	}
	const group = `{"Model":"customer-video"}`
	const lookup = `{"Model":"customer-video","BytedToken":"sample"}`
	const photo = `{"Name":"portrait","Model":"customer-video","AssetKind":"RealPerson","GroupId":"person","AssetType":"Image","URL":"https://1.1.1.1/p.jpg"}`
	assert.Contains(t, request("CreateVisualValidateSession", group, 422), "unsupported_asset_operation")
	request("GetVisualValidateResult", lookup, 422)
	assert.Contains(t, request("CreateAsset", photo, 422), "unsupported_asset_type")
	settings := ch.GetOtherSettings()
	settings.AssetProvider = "ry"
	settings.AssetVerificationMode = dto.AssetVerificationH5Redirect
	ch.SetOtherSettings(settings)
	require.NoError(t, fx.db.Save(ch).Error)
	request("CreateVisualValidateSession", group, 400)
	request("CreateVisualValidateSession", strings.TrimSuffix(group, "}")+`,"CallbackURL":"http://client.example"}`, 400)
	request("CreateAsset", strings.Replace(photo, "Image", "Video", 1), 422)
	request("CreateAsset", strings.Replace(photo, `"GroupId":"person"`, `"GroupId":" "`, 1), 400)
	assert.Zero(t, calls.Load())
	created := request("CreateVisualValidateSession", strings.TrimSuffix(group, "}")+`,"CallbackURL":"https://client.example/return"}`, 200)
	assert.JSONEq(t, `{"BytedToken":"sample","H5Link":"https://verify.example/start"}`, gjson.Get(created, "Result").Raw)
	assert.Zero(t, gjson.Get(request("ListAssetGroups", group, 200), "Result.TotalCount").Int())
	other := jdAssetTestRouter(fx.userID + 1)
	rec := httptest.NewRecorder()
	other.ServeHTTP(rec, httptest.NewRequest("POST", "/?Action=GetVisualValidateResult&Version=2024-01-01", strings.NewReader(lookup)))
	require.Equal(t, 404, rec.Code)
	assert.NotContains(t, rec.Body.String(), "sample")
	request("CreateAsset", photo, 404)
	for range 2 {
		early := request("GetVisualValidateResult", lookup, 400)
		assert.Contains(t, early, "verification_session_unavailable")
		assert.Contains(t, early, "保留原会话")
		assert.NotContains(t, early, "GroupId")
	}
	assert.Contains(t, request("GetVisualValidateResult", lookup, 502), "asset_upstream_error")
	assert.JSONEq(t, `{"GroupId":"person","Status":"Active"}`, gjson.Get(request("GetVisualValidateResult", lookup, 200), "Result").Raw)
	listed := request("ListAssetGroups", `{"Model":"customer-video","GroupType":"RealPerson"}`, 200)
	assert.EqualValues(t, 1, gjson.Get(listed, "Result.TotalCount").Int())
	assert.Equal(t, "person", gjson.Get(listed, "Result.Items.0.Id").String())
	assert.Equal(t, "LivenessFace", gjson.Get(listed, "Result.Items.0.GroupType").String())
	assert.NotContains(t, listed, "sample")
	assert.NotContains(t, listed, "H5Link")
	request("CreateAsset", strings.Replace(photo, "RealPerson", "General", 1), 404)
	assert.Contains(t, request("CreateAsset", photo, 200), `"Id":"photo"`)
	const queryPhoto = `{"Model":"customer-video","Id":"photo"}`
	assert.Contains(t, request("GetAsset", queryPhoto, 200), `"Reference":"asset://photo"`)
	var count int64
	require.NoError(t, fx.db.Model(&model.TaskCreateAttempt{}).Count(&count).Error)
	assert.Zero(t, count)
	settings.AssetVerificationMode = dto.AssetVerificationNone
	ch.SetOtherSettings(settings)
	require.NoError(t, fx.db.Save(ch).Error)
	request("GetVisualValidateResult", lookup, 422)
	assert.Contains(t, request("GetAsset", queryPhoto, 200), "asset://photo")
	video := jdVideoRequest(fx, http.MethodPost, jdVideoTasks, `{"model":"customer-video","duration":4,"content":[{"type":"image_url","role":"reference_image","image_url":{"url":"asset://photo"}},{"type":"text","text":"walk"}]}`)
	require.Equal(t, 200, video.Code, video.Body.String())
	assert.EqualValues(t, 9, calls.Load())
	settings.AssetVerificationMode = dto.AssetVerificationH5Redirect
	ch.SetOtherSettings(settings)
	require.NoError(t, fx.db.Save(ch).Error)
	require.NoError(t, fx.db.Model(&model.ChannelAssetScopeIdentity{}).Where("channel_id = ?", ch.Id).Update("identity", "new-tenant").Error)
	request("GetVisualValidateResult", lookup, 404)
	request("CreateAsset", photo, 404)
	assert.Zero(t, gjson.Get(request("ListAssetGroups", group, 200), "Result.TotalCount").Int())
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
	setupUpstreamAssetOwner(t, fx.db, fx.channelID, fx.userID)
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
		case "echo":
			fmt.Fprint(w, `{"Result":{"GroupId":" echo ","Status":"Active"}}`)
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
	scope, err := model.ChannelAssetReuseScope(ch.Id)
	require.NoError(t, err)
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
		{"echo", 502, "asset_upstream_error", ""},
		{"pending", 200, `"Status":"Processing"`, ""},
		{"failed", 200, `"Status":"Failed"`, ""},
	} {
		require.NoError(t, model.RecordAssetVerificationOwner(fx.userID, scope, tc.id))
		rec := httptest.NewRecorder()
		engine := gin.New()
		engine.POST("/", func(c *gin.Context) {
			c.Set("id", fx.userID)
			common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
			common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{Language: "zh-CN"})
		}, AssetActionResponse, AssetAction)
		engine.ServeHTTP(rec, httptest.NewRequest("POST", "/?Action=GetVisualValidateResult&Version=2024-01-01", strings.NewReader(fmt.Sprintf(`{"Model":"customer-video","BytedToken":%q}`, tc.id))))
		require.Equal(t, tc.status, rec.Code)
		assert.Contains(t, rec.Body.String(), tc.code)
		assert.NotContains(t, rec.Body.String(), "private")
		assert.NotContains(t, rec.Body.String(), "GroupId")
		assert.NotContains(t, rec.Body.String(), "C400999")
		assert.NotContains(t, rec.Body.String(), "different-session")
		assert.Empty(t, rec.Header().Get("Private-Header"))
		assert.Equal(t, tc.retry, rec.Header().Get("Retry-After"))
		assert.EqualValues(t, i+1, calls.Load())
	}
}
