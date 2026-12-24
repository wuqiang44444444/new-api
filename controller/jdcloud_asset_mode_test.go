package controller

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/plugins"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func jdAssetTestRouter(userID int) *gin.Engine {
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("id", userID)
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
	})
	router.POST("/", AssetActionResponse, AssetAction)
	router.POST("/v1/assets", CreateAsset)
	router.GET("/v1/assets/:asset_id", GetAsset)
	router.POST("/v1/asset-groups", CreateAssetGroup)
	router.GET("/v1/asset-groups/:group_id", GetAssetGroup)
	return router
}

func TestJDCloudAssetManagement(t *testing.T) {
	const groupID = "\u3000group-A "
	const detailGroupID = " group-B\t"
	const assetID = " asset-X\u3000"
	for _, tc := range []struct{ model, provider, project string }{
		{"sdan-2.5-ry", "ry", ""},
		{"sdan-2.5-ry", "ry", "team-ry"},
		{"sdan-2.5-hz", "hz_std", "customer01"},
		{"sdan-2.0-vy", "vy", ""},
		{"Sdan-2.5-vy", "vy", "team-vy"},
		{"sdan-2.0-tdapi", "tdapi", ""},
		{"sdan-2.5-tdapi", "tdapi", ""},
		{"sdan-2.5-flash-tdapi", "tdapi", "studio"},
		{"custom-model", "next+v2&provider=other#x", ""},
	} {
		t.Run(tc.model+"/"+tc.project, func(t *testing.T) {
			project := tc.project
			detailID := assetID
			if tc.provider == "vy" {
				detailID = "activated-asset"
			}

			fx := seedanceDraftFixture(t, dto.VideoUpstreamProtocolJDCloudModelArkV3, tc.model)
			setupUpstreamAssetOwner(t, fx.db, fx.channelID, fx.userID)
			var calls []string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls = append(calls, r.URL.Path)
				if r.URL.Path == "/v1/task/contents/generations/tasks" {
					assert.Empty(t, r.URL.RawQuery)
					var sent dto.ModelArkVideoCreateRequest
					if assert.NoError(t, common.DecodeJson(r.Body, &sent)) && assert.Len(t, sent.Content, 1) && assert.NotNil(t, sent.Content[0].ImageURL) {
						assert.Equal(t, tc.model, sent.Model)
						assert.Equal(t, "asset://"+detailID, sent.Content[0].ImageURL.URL)
					}
					_, _ = w.Write([]byte(`{"id":"cgt-round-trip"}`))
					return
				}
				assert.Equal(t, http.MethodPost, r.Method)
				assert.Equal(t, url.Values{"provider": {tc.provider}}, r.URL.Query())
				assert.Empty(t, r.URL.Fragment)
				assert.Equal(t, "Bearer provider-fixture-key", r.Header.Get("Authorization"))
				var body map[string]any
				if !assert.NoError(t, common.DecodeJson(r.Body, &body)) {
					return
				}
				if project == "" {
					assert.NotContains(t, body, "ProjectName")
				} else {
					assert.Equal(t, project, body["ProjectName"])
				}
				var result map[string]string
				switch r.URL.Path {
				case "/v1/asset/CreateAssetGroup":
					assert.Equal(t, "AIGC", body["GroupType"])
					result = map[string]string{"Id": groupID}
				case "/v1/asset/GetAssetGroup":
					assert.Equal(t, groupID, body["Id"])
					result = map[string]string{"Id": groupID}
				case "/v1/asset/CreateAsset":
					assert.Equal(t, groupID, body["GroupId"])
					assert.Equal(t, "Image", body["AssetType"])
					result = map[string]string{"Id": assetID}
				case "/v1/asset/GetAsset":
					assert.Equal(t, assetID, body["Id"])
					result = map[string]string{"Id": detailID, "GroupId": detailGroupID, "Status": "Active"}
				default:
					t.Errorf("unexpected asset operation %s", r.URL.Path)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				raw, err := common.Marshal(map[string]any{"Result": result})
				if assert.NoError(t, err) {
					_, _ = w.Write(raw)
				}
			}))
			defer upstream.Close()
			var channel model.Channel
			require.NoError(t, fx.db.First(&channel, fx.channelID).Error)
			channel.BaseURL = &upstream.URL
			settings := dto.ChannelOtherSettings{VideoUpstreamProtocol: dto.VideoUpstreamProtocolJDCloudModelArkV3, AssetUpstreamProtocol: dto.AssetUpstreamProtocolJDCloud, AssetMinURLTTLSeconds: 60, AssetProvider: tc.provider, AssetProviderProject: project}
			channel.SetOtherSettings(settings)
			require.NoError(t, fx.db.Save(&channel).Error)
			groupRequest := dto.CreateAssetGroupRequest{Model: "customer-video", GroupKind: "general", Name: "test"}
			router := jdAssetTestRouter(fx.userID)
			call := func(method, path string, input any, wantStatus int, out any) {
				t.Helper()
				var body []byte
				if input != nil {
					var err error
					body, err = common.Marshal(input)
					require.NoError(t, err)
				}
				req := httptest.NewRequest(method, path, bytes.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				router.ServeHTTP(w, req)
				require.Equal(t, wantStatus, w.Code, w.Body.String())
				require.NoError(t, common.Unmarshal(w.Body.Bytes(), out))
			}
			var result struct {
				Result struct{ Id, GroupId, Reference string }
			}
			call(http.MethodPost, "/?Action=CreateAssetGroup&Version=2024-01-01", gin.H{"Model": "customer-video", "Name": "test"}, http.StatusOK, &result)
			require.Equal(t, groupID, result.Result.Id)
			call(http.MethodPost, "/?Action=GetAssetGroup&Version=2024-01-01", gin.H{"Model": "customer-video", "Id": groupID}, http.StatusOK, &result)
			require.Equal(t, groupID, result.Result.Id)
			explicitGroupID := groupID
			if project != "" {
				require.NoError(t, fx.db.AutoMigrate(&model.ChannelDefaultAssetGroup{}))
				require.NoError(t, model.DB.Create(&model.ChannelDefaultAssetGroup{ChannelID: channel.Id, ProviderGroupID: groupID}).Error)
				explicitGroupID = ""
			}
			call(http.MethodPost, "/?Action=CreateAsset&Version=2024-01-01", gin.H{"Model": "customer-video", "Name": "image", "AssetType": "Image", "GroupId": explicitGroupID, "URL": "https://1.1.1.1/source.png"}, http.StatusOK, &result)
			require.Equal(t, assetID, result.Result.Id)
			call(http.MethodPost, "/?Action=GetAsset&Version=2024-01-01", gin.H{"Model": "customer-video", "Id": assetID}, http.StatusOK, &result)
			detail := result.Result
			require.Equal(t, detailID, detail.Id)
			assert.Empty(t, detail.GroupId, "unowned upstream group must not be disclosed")
			require.Equal(t, "asset://"+detailID, detail.Reference)
			body, err := common.Marshal(map[string]any{"model": "customer-video", "duration": 4, "content": []dto.ModelArkVideoContent{{Type: "image_url", Role: common.GetPointer("reference_image"), ImageURL: &dto.VideoMediaURL{URL: detail.Reference}}}})
			require.NoError(t, err)
			require.Contains(t, fx.submitCreateBody(string(body)), "cgt-round-trip")
			require.NoError(t, fx.db.AutoMigrate(&model.FunCloudHostedAssetGroup{}))
			var hosted dto.AssetGroupResponse
			call(http.MethodPost, "/v1/asset-groups", groupRequest, http.StatusCreated, &hosted)
			require.NotEmpty(t, hosted.ID)
			assert.NotEqual(t, groupID, hosted.ID)
			var stored dto.AssetGroupResponse
			call(http.MethodGet, "/v1/asset-groups/"+hosted.ID+"?model=customer-video", nil, http.StatusOK, &stored)
			assert.Equal(t, hosted.ID, stored.ID)
			assert.Equal(t, []string{"/v1/asset/CreateAssetGroup", "/v1/asset/GetAssetGroup", "/v1/asset/CreateAsset", "/v1/asset/GetAsset", "/v1/task/contents/generations/tasks"}, calls)
		})
	}
}

func TestJDCloudRejectsInvalidAssetAndGroupIDs(t *testing.T) {
	fx := newSeedanceFundsFixture(t)
	scope := setupUpstreamAssetOwner(t, fx.db, fx.channelID, fx.userID, "lookup-id")

	router := jdAssetTestRouter(fx.userID)

	var channel model.Channel
	require.NoError(t, fx.db.First(&channel, fx.channelID).Error)
	channel.SetOtherSettings(dto.ChannelOtherSettings{VideoUpstreamProtocol: dto.VideoUpstreamProtocolJDCloudModelArkV3, AssetUpstreamProtocol: dto.AssetUpstreamProtocolJDCloud, AssetMinURLTTLSeconds: 60, AssetProvider: "ry"})
	require.NoError(t, fx.db.Save(&channel).Error)
	for _, id := range []string{"lookup-id", "group-A"} {
		require.NoError(t, channel.RegisterCustomerGroup(fx.userID, scope, model.AssetGroupSummary{ID: id, Name: "test"}, ""))
	}
	for _, tc := range []struct{ name, result string }{
		{"missing", `{"Status":"Active"}`},
		{"wrong-type", `{"Id":7,"Status":"Active"}`},
		{"whitespace", `{"Id":" \t\u3000","Status":"Active"}`},
		{"empty", `{"Id":"","Status":"Active"}`},
		{"null", `{"Id":null,"Status":"Active"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{"Result":` + tc.result + `}`))
			}))
			defer upstream.Close()
			channel.BaseURL = &upstream.URL
			require.NoError(t, fx.db.Save(&channel).Error)
			for _, op := range []struct{ action, body string }{
				{"CreateAsset", `{"Model":"customer-video","AssetType":"Image","GroupId":"group-A","Name":"test","URL":"https://1.1.1.1/source.png"}`},
				{"GetAsset", `{"Model":"customer-video","Id":"lookup-id"}`},
				{"CreateAssetGroup", `{"Model":"customer-video","Name":"test"}`},
				{"GetAssetGroup", `{"Model":"customer-video","Id":"lookup-id"}`},
			} {
				t.Run(op.action, func(t *testing.T) {
					req := httptest.NewRequest(http.MethodPost, "/?Action="+op.action+"&Version=2024-01-01", strings.NewReader(op.body))
					req.Header.Set("Content-Type", "application/json")
					w := httptest.NewRecorder()
					router.ServeHTTP(w, req)
					require.Equal(t, http.StatusBadGateway, w.Code, w.Body.String())
					var response map[string]any
					require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
					assert.Contains(t, w.Body.String(), `"Code":"asset_upstream_error"`)
					assert.NotContains(t, response, "Result")
					assert.NotContains(t, response, "id")
					assert.NotContains(t, response, "reference")
				})
			}
		})
	}
}

func TestJDCloudModeSwitchPreservesHostedResources(t *testing.T) {
	fx := newSeedanceFundsFixture(t)
	setupUpstreamAssetOwner(t, fx.db, fx.channelID, fx.userID)

	require.NoError(t, fx.db.AutoMigrate(&model.FunCloudHostedAssetGroup{}, &model.FunCloudHostedAsset{}))
	var channel model.Channel
	require.NoError(t, fx.db.First(&channel, fx.channelID).Error)
	channel.ModelMapping = common.GetPointer(`{"customer-video":"sdan-2.5-ry"}`)
	settings := dto.ChannelOtherSettings{VideoUpstreamProtocol: dto.VideoUpstreamProtocolJDCloudModelArkV3, AssetUpstreamProtocol: dto.AssetUpstreamProtocolNone}
	channel.SetOtherSettings(settings)
	require.NoError(t, fx.db.Save(&channel).Error)
	other := channel
	other.Id = 0
	other.Models = "hosted-model"
	other.ModelMapping = common.GetPointer(`{"hosted-model":"sdan-2.5-ry"}`)
	require.NoError(t, fx.db.Create(&other).Error)

	group, err := service.HostedAssets.CreateAssetGroup(t.Context(), "default", fx.userID, dto.CreateAssetGroupRequest{Model: "customer-video", GroupKind: "general", Name: "original"})
	require.NoError(t, err)
	const assetID = "fhas_existing"
	require.NoError(t, model.CreateFunCloudHostedAsset(&model.FunCloudHostedAsset{ID: assetID, UserID: fx.userID, Model: "customer-video", GroupID: group.ID, ObjectKey: "test/image", Status: model.FunCloudHostedAssetStatusReady}))
	var calls []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var lookup struct{ ID string }
		if !assert.NoError(t, common.DecodeJson(r.Body, &lookup)) {
			return
		}
		calls = append(calls, r.URL.Path+" "+lookup.ID)
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer upstream.Close()
	channel.BaseURL = &upstream.URL
	settings.AssetUpstreamProtocol = dto.AssetUpstreamProtocolJDCloud
	settings.AssetProvider = "ry"
	settings.AssetMinURLTTLSeconds = 60
	channel.SetOtherSettings(settings)
	require.NoError(t, fx.db.Save(&channel).Error)
	_, err = service.UpstreamAssets.GetAsset(t.Context(), "default", fx.userID, "customer-video", assetID)
	require.ErrorIs(t, err, service.ErrAssetNotFound)
	_, err = service.UpstreamAssets.GetAssetGroup(t.Context(), "default", fx.userID, "customer-video", group.ID, false)
	require.ErrorIs(t, err, service.ErrAssetNotFound)
	_, err = service.UpstreamAssets.UpdateAsset(t.Context(), "default", fx.userID, assetID, dto.UpdateAssetRequest{Model: "customer-video", Name: "new-name"})
	require.ErrorIs(t, err, service.ErrAssetNotFound)
	err = service.UpstreamAssets.DeleteAsset(t.Context(), "default", fx.userID, "customer-video", assetID)
	require.ErrorIs(t, err, service.ErrAssetNotFound)
	stored, err := model.GetFunCloudHostedAsset(fx.userID, assetID)
	require.NoError(t, err)
	require.NotNil(t, stored)
	visible, err := service.HostedAssets.GetAssetGroup(t.Context(), "default", fx.userID, "customer-video", group.ID, false)
	require.NoError(t, err)
	assert.Equal(t, group.ID, visible.ID)
	require.NoError(t, service.HostedAssets.DeleteAsset(t.Context(), "default", fx.userID, "hosted-model", assetID))
	stored, err = model.GetFunCloudHostedAsset(fx.userID, assetID)
	require.NoError(t, err)
	assert.Nil(t, stored)
	assert.Empty(t, calls)
}

func TestJDCloudDefaultGroupAndMediaShareConfiguredProvider(t *testing.T) {
	fx := seedanceDraftFixture(t, dto.VideoUpstreamProtocolJDCloudModelArkV3, "sdan-2.5-tdapi")
	setupUpstreamAssetOwner(t, fx.db, fx.channelID, fx.userID)
	require.NoError(t, fx.db.AutoMigrate(&model.SeedanceGroupDispatch{}, &model.SeedanceSaveReceipt{}, &model.Ability{}, &model.AuditLog{}))
	var channel model.Channel
	require.NoError(t, fx.db.First(&channel, fx.channelID).Error)
	var calls []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "provider=tdapi", r.URL.RawQuery)
		var body struct{ ProjectName, Name, GroupId, AssetType, URL string }
		if !assert.NoError(t, common.DecodeJson(r.Body, &body)) {
			return
		}
		assert.Equal(t, "studio", body.ProjectName)
		switch r.URL.Path {
		case "/v1/asset/CreateAssetGroup":
			assert.Equal(t, service.DefaultAssetGroupName, body.Name)
			_, _ = w.Write([]byte(`{"Result":{"Id":" default-group "}}`))
		case "/v1/asset/CreateAsset":
			assert.Equal(t, " default-group ", body.GroupId)
			calls = append(calls, body.AssetType+" "+body.URL)
			_, _ = fmt.Fprintf(w, `{"Result":{"Id":"asset-%d"}}`, len(calls))
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	channel.BaseURL = &upstream.URL
	settings := dto.ChannelOtherSettings{VideoUpstreamProtocol: dto.VideoUpstreamProtocolJDCloudModelArkV3,
		AssetUpstreamProtocol: dto.AssetUpstreamProtocolJDCloud, AssetMinURLTTLSeconds: 3600, AssetProviderProject: "studio"}
	channel.SetOtherSettings(settings)
	settings.AssetProvider = "tdapi"
	channel.SetOtherSettings(settings)
	require.NoError(t, fx.db.Save(&channel).Error)
	_, ok := seedanceSaveTestRequest(t, "PUT", "/api/channel/", map[string]any{"id": channel.Id, "seedance_plugin_version": plugins.SeedanceVersion()}, "prepare", "", UpdateChannel)
	require.True(t, ok)
	for _, media := range []struct{ kind, ext string }{{"image", "png"}, {"video", "mp4"}, {"audio", "mp3"}, {"audio", "wav"}} {
		_, err := service.UpstreamAssets.CreateAsset(t.Context(), "default", fx.userID, dto.CreateAssetRequest{
			Model: "customer-video", AssetKind: "general", MediaType: media.kind, Name: "sample",
			Source: dto.AssetSource{Type: "url", URL: "https://1.1.1.1/sample." + media.ext},
		})
		require.NoError(t, err)
	}
	f := model.AssetListFilter{Page: 1, PageSize: 20}
	rows, total, err := service.UpstreamAssets.ListAssets(t.Context(), "default", fx.userID, "customer-video", f)
	require.NoError(t, err)
	require.EqualValues(t, 4, total)
	for _, row := range rows {
		assert.Empty(t, row.GroupID)
	}
	f.GroupID = " default-group "
	rows, total, err = service.UpstreamAssets.ListAssets(t.Context(), "default", fx.userID, "customer-video", f)
	require.NoError(t, err)
	assert.Empty(t, rows)
	assert.Zero(t, total)
	assert.Equal(t, []string{
		"Image https://1.1.1.1/sample.png", "Video https://1.1.1.1/sample.mp4",
		"Audio https://1.1.1.1/sample.mp3", "Audio https://1.1.1.1/sample.wav",
	}, calls)
}
