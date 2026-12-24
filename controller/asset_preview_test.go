package controller

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestHostedAssetPreviewAndList(t *testing.T) {
	fx := newMiniMaxFundsFixture(t)
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"asset_setting.enabled": "true"}))
	require.NoError(t, fx.db.AutoMigrate(&model.FunCloudHostedAsset{}, &model.FunCloudHostedAssetGroup{}))
	old := system_setting.ServerAddress
	system_setting.ServerAddress = "https://preview.example.test"
	t.Cleanup(func() { system_setting.ServerAddress = old })
	store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/assets/fixture.jpg", r.URL.Path)
		if r.Method == "HEAD" {
			w.Header().Set("Content-Length", "12")
			return
		}
		assert.Empty(t, r.Header.Get("Authorization"))
		assert.Equal(t, "bytes=0-2", r.Header.Get("Range"))
		w.Header().Set("Content-Range", "bytes 0-2/12")
		w.Header().Set("Set-Cookie", "private")
		w.WriteHeader(206)
		_, _ = w.Write([]byte("img"))
	}))
	t.Cleanup(store.Close)
	data, err := common.Marshal(system_setting.ObjectStorageConfig{Backend: "s3", Endpoint: store.URL, Bucket: "assets", AccountName: "fixture", Region: "us-east-1", Credential: "fixture-secret", Revision: "preview"})
	require.NoError(t, err)
	model.NotifyObjectStorageSettingUpdate(string(data))
	t.Cleanup(func() { model.NotifyObjectStorageSettingUpdate("") })
	item := model.FunCloudHostedAsset{ID: "fhas_preview", UserID: fx.userID, Model: "customer-video", Name: "picture", MediaType: "image", MimeType: "image/jpeg", SizeBytes: 12, Status: "ready", ObjectKey: "fixture.jpg",
		StorageLocation: model.FunCloudHostedStorageLocation{Backend: "s3", Endpoint: store.URL, Bucket: "assets"}}
	require.NoError(t, model.CreateFunCloudHostedAsset(&item))
	group := model.FunCloudHostedAssetGroup{ID: "fhgrp_test", UserID: fx.userID, Name: "portraits", Description: "description"}
	require.NoError(t, model.CreateFunCloudHostedAssetGroup(&group))
	request := func(path string, uid int, handler gin.HandlerFunc) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest("GET", path, nil)
		c.Request.Header.Set("Range", "bytes=0-2")
		c.Request.Header.Set("Authorization", "private")
		c.Set("id", uid)
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		c.Params = gin.Params{{Key: "asset_id", Value: item.ID}, {Key: "group_id", Value: group.ID}}
		handler(c)
		c.Writer.WriteHeaderNow()
		return rec
	}
	path := "/v1/assets/fhas_preview?model=customer-video"
	require.Equal(t, 404, request(path, fx.userID+1, GetAsset).Code)
	rec := request(path, fx.userID, GetAsset)
	require.Equal(t, 200, rec.Code)
	assert.Equal(t, "private, no-store", rec.Header().Get("Cache-Control"))
	detail := gjson.ParseBytes(rec.Body.Bytes())
	assert.Equal(t, "picture", detail.Get("name").String())
	assert.Equal(t, "image", detail.Get("media_type").String())
	assert.Equal(t, "default", detail.Get("project_name").String())
	assert.Equal(t, time.Unix(item.CreatedAt, 0).UTC().Format(time.RFC3339), detail.Get("create_time").String())
	assert.Equal(t, "asset://fhas_preview", detail.Get("reference").String())
	assert.False(t, strings.Contains(rec.Body.String(), store.URL) || strings.Contains(rec.Body.String(), "fixture.jpg"))
	preview, err := url.Parse(detail.Get("url").String())
	require.True(t, err == nil && preview.Host == "preview.example.test" && preview.Path == "/v1/asset-preview")
	page := request("/v1/assets?model=customer-video", fx.userID, ListHostedAssets)
	require.Equal(t, 200, page.Code)
	row := gjson.GetBytes(page.Body.Bytes(), "data.0")
	assert.False(t, row.Get("url").Exists())
	assert.False(t, row.Get("URL").Exists())
	assert.Equal(t, detail.Get("update_time").String(), row.Get("update_time").String())
	assert.NotEmpty(t, row.Get("update_time").String())
	gd := request("/v1/asset-groups/fhgrp_test?model=customer-video", fx.userID, GetAssetGroup)
	require.Equal(t, 200, gd.Code)
	assert.Equal(t, "portraits", gjson.GetBytes(gd.Body.Bytes(), "name").String())
	assert.Equal(t, "description", gjson.GetBytes(gd.Body.Bytes(), "description").String())
	assert.Equal(t, "general", gjson.GetBytes(gd.Body.Bytes(), "group_kind").String())
	assert.NotEmpty(t, gjson.GetBytes(gd.Body.Bytes(), "update_time").String())
	groupList := request("/v1/asset-groups?model=customer-video", fx.userID, ListHostedAssetGroups)
	require.Equal(t, http.StatusOK, groupList.Code)
	groupRow := gjson.GetBytes(groupList.Body.Bytes(), "data.0")
	assert.Equal(t, group.ID, groupRow.Get("id").String())
	assert.Equal(t, "default", groupRow.Get("project_name").String())
	assert.Equal(t, gjson.GetBytes(gd.Body.Bytes(), "update_time").String(), groupRow.Get("update_time").String())
	assert.False(t, groupRow.Get("url").Exists())
	link := preview.RequestURI()
	require.Equal(t, 404, request(link+"invalid", 0, AssetPreview).Code)
	content := request(link, 0, AssetPreview)
	require.Equal(t, 206, content.Code)
	assert.Equal(t, "img", content.Body.String())
	assert.Empty(t, content.Header().Get("Set-Cookie"))
	assert.Equal(t, "image/jpeg", content.Header().Get("Content-Type"))
	require.NoError(t, fx.db.Model(&model.User{}).Where("id = ?", fx.userID).Update("status", common.UserStatusDisabled).Error)
	require.Equal(t, 404, request(link, 0, AssetPreview).Code)
	require.NoError(t, fx.db.Model(&model.User{}).Where("id = ?", fx.userID).Update("status", common.UserStatusEnabled).Error)
	require.Equal(t, 206, request(link, 0, AssetPreview).Code)
	deleted, err := model.MarkFunCloudHostedAssetDeleted(fx.userID, item.ID)
	require.NoError(t, err)
	require.True(t, deleted)
	require.Equal(t, 404, request(link, 0, AssetPreview).Code)
}

func TestJDAssetPreviewIsDetailOnlyAndBoundToScope(t *testing.T) {
	fx := seedanceDraftFixture(t, dto.VideoUpstreamProtocolJDCloudModelArkV3, "sdan-2.5-tdapi")
	setupUpstreamAssetOwner(t, fx.db, fx.channelID, fx.userID, "owned")
	old := system_setting.ServerAddress
	system_setting.ServerAddress = "https://preview.example.test"
	t.Cleanup(func() { system_setting.ServerAddress = old })
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, "/v1/asset/GetAsset", r.URL.Path)
		_, _ = io.WriteString(w, `{"Result":{"Id":"owned","Status":"Active","URL":"https://ark-test.tos-cn-beijing.volces.com/preview?X-Tos-Signature=fixture&X-Tos-Date=mock&X-Tos-Expires=41400"}}`)
	}))
	t.Cleanup(upstream.Close)
	var ch model.Channel
	require.NoError(t, fx.db.First(&ch, fx.channelID).Error)
	ch.BaseURL = &upstream.URL
	ch.SetOtherSettings(dto.ChannelOtherSettings{VideoUpstreamProtocol: dto.VideoUpstreamProtocolJDCloudModelArkV3, AssetUpstreamProtocol: dto.AssetUpstreamProtocolJDCloud, AssetProvider: "tdapi", AssetMinURLTTLSeconds: 60})
	require.NoError(t, fx.db.Save(&ch).Error)
	engine := jdAssetTestRouter(fx.userID)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest("POST", "/?Action=GetAsset&Version=2024-01-01", strings.NewReader(`{"Model":"customer-video","Id":"owned"}`)))
	require.Equal(t, 200, rec.Code)
	assert.False(t, strings.Contains(rec.Body.String(), "volces.com") || strings.Contains(rec.Body.String(), "X-Tos-"))
	link, err := url.Parse(gjson.GetBytes(rec.Body.Bytes(), "Result.URL").String())
	require.True(t, err == nil && link.Host == "preview.example.test" && link.Path == "/v1/asset-preview" && link.Query().Get("access_token") != "")
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest("POST", "/?Action=ListAssets&Version=2024-01-01", strings.NewReader(`{"Model":"customer-video"}`)))
	require.Equal(t, 200, rec.Code)
	row := gjson.GetBytes(rec.Body.Bytes(), "Result.Items.0")
	require.Equal(t, "owned", row.Get("Id").String())
	assert.False(t, row.Get("URL").Exists() || row.Get("url").Exists())
	require.NoError(t, fx.db.Model(&model.ChannelAssetScopeIdentity{}).Where("channel_id = ?", ch.Id).Update("identity", "replacement").Error)
	preview := gin.New()
	preview.GET("/v1/asset-preview", AssetPreview)
	rec = httptest.NewRecorder()
	preview.ServeHTTP(rec, httptest.NewRequest("GET", link.RequestURI(), nil))
	assert.Equal(t, 404, rec.Code)
	assert.EqualValues(t, 1, calls.Load())
}
