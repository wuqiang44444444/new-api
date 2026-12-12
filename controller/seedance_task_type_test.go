package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSeedanceTaskTypeOnProviderWire(t *testing.T) {
	for _, tc := range []struct {
		name, provider     string
		protocol           dto.VideoUpstreamProtocol
		taskType, wantType string
		duration           int
		rejected           bool
	}{
		{"Vidu domestic edit", "viduq3.1-drama-std", dto.VideoUpstreamProtocolViduModelArkV3, "edit", "edit", -1, false},
		{"Vidu overseas extend", "viduq3.1-drama-ab-std", dto.VideoUpstreamProtocolViduModelArkV3, "extend", "extend", 4, false},
		{"Vidu Q3 explicit auto", "viduq3-drama-std", dto.VideoUpstreamProtocolViduModelArkV3, "auto", "auto", 4, false},
		{"Vidu overseas Q3 reference", "viduq3-drama-ab-std", dto.VideoUpstreamProtocolViduModelArkV3, "reference", "reference", 4, false},
		{"Vidu omitted with video", "viduq3.1-drama-ab-std", dto.VideoUpstreamProtocolViduModelArkV3, "", "", 4, false},
		{"FunCloud omitted with video", "seedance-2-5", dto.VideoUpstreamProtocolFunCloudModelArkV3, "", "", 4, false},
		{"FunCloud explicit edit", "seedance-2-5", dto.VideoUpstreamProtocolFunCloudModelArkV3, "edit", "edit", -1, false},
		{"FunCloud mini cannot edit", "seedance-2-0-mini", dto.VideoUpstreamProtocolFunCloudModelArkV3, "edit", "", 4, true},
		{"Moxing 0818 edit", "doubao-seedance-2-0-260128-0818", dto.VideoUpstreamProtocolMoxingModelArkV1, "edit", "editing", -1, false},
		{"Moxing 0818 extend", "doubao-seedance-2-0-260128-0818", dto.VideoUpstreamProtocolMoxingModelArkV1, "extend", "extension", 4, false},
		{"Moxing 2.5 explicit reference", "doubao-seedance-2-5-260628", dto.VideoUpstreamProtocolMoxingModelArkV1, "reference", "", 4, true},
		{"Synlink cannot extend", "doubao-seedance-2-0-260128", dto.VideoUpstreamProtocolSynlinkVideoV1, "extend", "", 4, true},
		{"TokenSave cannot edit", "doubao-seedance-2-0-260128", dto.VideoUpstreamProtocolTokenSaveMediaTaskV1, "edit", "", 4, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := seedanceDraftFixture(t, tc.protocol, tc.provider)
			extra := ""
			if tc.taskType != "" {
				extra = fmt.Sprintf(`,"omni_reference_task_type":%q`, tc.taskType)
			}
			req := fmt.Sprintf(`{"model":"customer-video","content":[{"type":"text","text":"A landscape"},{"type":"video_url","role":"reference_video","video_url":{"url":"https://fixture.example/reference.mp4"}}],"duration":%d,"bitrate_mode":{"x":1}%s}`, tc.duration, extra)
			response := fx.submitCreateBody(req)
			if tc.rejected {
				assert.Contains(t, response, "omni_reference_task_type")
				assert.Zero(t, fx.createCalls.Load())
				assert.Equal(t, seedanceFundsInitialQuota, fx.userQuota())
				return
			}
			// Some protocols require a different acceptance envelope. Inspect the
			// received POST independently of response normalization.
			require.EqualValues(t, 1, fx.createCalls.Load(), response)
			var wire map[string]any
			require.NoError(t, common.Unmarshal(fx.createRequestBody(), &wire))
			assert.NotContains(t, wire, "bitrate_mode")
			assert.Equal(t, tc.provider, wire["model"])
			assert.EqualValues(t, tc.duration, wire["duration"])
			if tc.wantType == "" {
				assert.NotContains(t, wire, "omni_reference_task_type")
			} else {
				assert.Equal(t, tc.wantType, wire["omni_reference_task_type"])
			}
			if tc.protocol == dto.VideoUpstreamProtocolViduModelArkV3 {
				id := decodeSeedanceFundsCreateID(t, response)
				if tc.duration == -1 {
					task := fx.loadTask(id)
					assert.Contains(t, string(task.PrivateData.AsyncBilling.BillingProbe.Body), `"duration_seconds":30`)
				}
				assert.Equal(t, "adaptive", wire["ratio"])
				assert.Equal(t, "720p", wire["resolution"])
				assert.Equal(t, false, wire["generate_audio"])
			}
		})
	}
}

func TestJDCloudOpaqueBitrateModeAndFailedTask(t *testing.T) {
	for _, value := range []string{`"high"`, `null`, `{"n":900719925474099312345,"list":[false,null]}`, `"unknown"`} {
		t.Run(value, func(t *testing.T) {
			fx := seedanceDraftFixture(t, dto.VideoUpstreamProtocolJDCloudModelArkV3, "sdan-2.5-ry")
			ch := jdImageChannel(t, fx, dto.AssetUpstreamProtocolNone, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/asset/CreateAsset":
					fmt.Fprint(w, `{"Result":{"Id":"sample"}}`)
				case "/v1/asset/GetAsset":
					fmt.Fprint(w, `{"Result":{"Id":"sample","Status":"Active"}}`)
				default:
					fx.server.Config.Handler.ServeHTTP(w, r)
				}
			})
			require.NoError(t, model.DB.Create(&model.ChannelDefaultAssetGroup{ChannelID: ch.Id, ProviderGroupID: "group"}).Error)
			req := `{"model":"customer-video","content":[{"type":"text","text":"A landscape"},{"type":"image_url","role":"reference_image","image_url":{"url":"https://1.1.1.1/ref.png"}}],"duration":4,"omni_reference_task_type":"reference","bitrate_mode":` + value + `}`
			id := decodeSeedanceFundsCreateID(t, fx.submitCreateBody(req))
			var wire map[string]common.RawMessage
			require.NoError(t, common.Unmarshal(fx.createRequestBody(), &wire))
			assert.Equal(t, value, string(wire["bitrate_mode"]))
			assert.Equal(t, `"reference"`, string(wire["omni_reference_task_type"]))
			assert.Equal(t, "4", string(wire["duration"]))
			if value == `"unknown"` {
				require.Less(t, fx.userQuota(), seedanceFundsInitialQuota)
				fx.queryBodyRes.Store(`{"id":"prov-task-1","status":"failed","error":{"code":"InvalidParameter","message":"invalid bitrate_mode"}}`)
				fx.pollOnce(id)
				task := fx.loadTask(id)
				assert.EqualValues(t, model.TaskStatusFailure, task.Status)
				assert.Zero(t, task.Quota)
				assert.Equal(t, seedanceFundsInitialQuota, fx.userQuota())
				assert.EqualValues(t, 1, fx.createCalls.Load())
			}
		})
	}
}

func TestSeedanceTaskTypeOnOtherCreateProtocols(t *testing.T) {
	for _, tc := range []struct {
		protocol           dto.VideoUpstreamProtocol
		provider, taskType string
		forward            bool
	}{
		{dto.VideoUpstreamProtocolModelArkV3Volcengine, "doubao-seedance-2-5-260628", "reference", true},
		{dto.VideoUpstreamProtocolModelArkV3BytePlus, "dreamina-seedance-2-5-260628", "reference", true},
		{dto.VideoUpstreamProtocolArkMediaV1, "ep-reviewed", "reference", true},
		{dto.VideoUpstreamProtocolNexhinaModelArkV3, "doubao-seedance-2-0-mini-260615", "auto", true},
		{dto.VideoUpstreamProtocolModelArkV3CMCC, "doubao-seedance-2.0", "auto", true},
		{dto.VideoUpstreamProtocolFeicaiVideosV1, "seedance-2.0-vip-720p-mini-azhw", "auto", false},
		{dto.VideoUpstreamProtocolTokenSaveMediaTaskV1, "doubao-seedance-2-0-260128", "auto", false},
		{dto.VideoUpstreamProtocolSynlinkVideoV1, "doubao-seedance-2-0-260128", "auto", false},
	} {
		t.Run(string(tc.protocol), func(t *testing.T) {
			fx := seedanceDraftFixture(t, tc.protocol, tc.provider)
			response := fx.submitCreateBody(fmt.Sprintf(`{"model":"customer-video","content":[{"type":"text","text":"A landscape"}],"duration":4,"resolution":"720p","ratio":"16:9","omni_reference_task_type":%q,"bitrate_mode":null}`, tc.taskType))
			require.EqualValues(t, 1, fx.createCalls.Load(), response)
			var wire map[string]any
			require.NoError(t, common.Unmarshal(fx.createRequestBody(), &wire))
			assert.NotContains(t, wire, "bitrate_mode")
			if tc.forward {
				assert.Equal(t, tc.taskType, wire["omni_reference_task_type"])
			} else {
				assert.NotContains(t, wire, "omni_reference_task_type")
			}
		})
	}
}

func TestFunCloudEffectiveEditBilling(t *testing.T) {
	const price = `u("billing_mode") == "per-token" ? tier("tokens", u("tokens") / 1000000) : tier("seconds", u("duration_seconds") * 0.01)`
	for _, tc := range []struct {
		provider, taskType, mode string
		seconds, hold            int
	}{
		{"seedance-2-5", "edit", "per-token", 30, 50000},
		{"seedance-2-5", "", "per-token", 30, 50000},
		{"seedance-2-5", "auto", "per-token", 30, 50000},
		{"seedance-2-5", "extend", "per-second", 4, 20000},
		{"seedance-2-0", "edit", "per-second", 4, 20000},
	} {
		t.Run(tc.provider+"/"+tc.taskType, func(t *testing.T) {
			fx := seedanceDraftFixture(t, dto.VideoUpstreamProtocolFunCloudModelArkV3, tc.provider)
			prices, err := common.Marshal(map[string]string{"customer-video": price})
			require.NoError(t, err)
			require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"billing_setting.billing_expr": string(prices)}))
			body := `{"model":"customer-video","content":[{"type":"text","text":"A landscape"},{"type":"video_url","role":"reference_video","video_url":{"url":"https://fixture.example/reference.mp4"}}],"duration":4`
			if tc.taskType != "" {
				body += fmt.Sprintf(`,"omni_reference_task_type":%q`, tc.taskType)
			}
			id := decodeSeedanceFundsCreateID(t, fx.submitCreateBody(body+"}"))
			task := fx.loadTask(id)
			facts := task.PrivateData.AsyncBilling.TieredSnapshot.UsageFacts
			assert.Equal(t, tc.mode, facts["billing_mode"])
			assert.EqualValues(t, tc.seconds, facts["duration_seconds"])
			assert.Equal(t, seedanceFundsInitialQuota-tc.hold, fx.userQuota())
			fx.queryBodyRes.Store(seedanceDraftResult("prov-task-1", "720p", "", 38830))
			fx.pollOnce(id)
			require.EqualValues(t, model.TaskStatusSuccess, fx.loadTask(id).Status)
			if tc.mode == "per-token" {
				assert.Equal(t, seedanceFundsInitialQuota-19415, fx.userQuota())
			} else {
				assert.Equal(t, seedanceFundsInitialQuota-tc.hold, fx.userQuota())
			}
		})
	}
}

func TestFeicaiUnsupportedOperationBeforePricingAndHold(t *testing.T) {
	for _, pricing := range []string{"tiered_expr", "per_call"} {
		t.Run(pricing, func(t *testing.T) {
			fx := seedanceDraftFixture(t, dto.VideoUpstreamProtocolFeicaiVideosV1, "seedance-2.0-vip-720p-mini-azhw")
			if pricing == "per_call" {
				require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"billing_setting.billing_mode": "{}", "billing_setting.billing_expr": "{}"}))
				previousPrices := ratio_setting.ModelPrice2JSONString()
				t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(previousPrices)) })
				require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"customer-video":0.01}`))
			}
			response := fx.submitCreateBody(`{"model":"customer-video","content":[{"type":"text","text":"A landscape"}],"duration":4,"omni_reference_task_type":"edit"}`)
			assert.Contains(t, response, `"code":"invalid_video_parameter"`)
			assertNoAdditionalDraftAttempt(t, fx, 0, seedanceFundsInitialQuota)
		})
	}
}

func TestJDCloudFlashCustomerAliasReturnsArkTaskID(t *testing.T) {
	const base = "/api/v3/contents/generations/tasks"
	const upstreamID = "cgt-flash-alias"
	fx := seedanceDraftFixture(t, dto.VideoUpstreamProtocolJDCloudModelArkV3, "sdan-2.5-flash-tdapi")
	fx.engine.GET(base+"/:task_id", middleware.TaskClientProtocol(model.TaskClientProtocolModelArkV3), middleware.VideoTaskReadTokenAuth(), ModelArkVideoGet)
	fx.engine.GET(base, middleware.TaskClientProtocol(model.TaskClientProtocolModelArkV3), middleware.VideoTaskReadTokenAuth(), ModelArkVideoList)
	fx.createBodyRes.Store(`{"id":"cgt-flash-alias"}`)
	var created dto.ModelArkVideoCreated
	require.NoError(t, common.UnmarshalJsonStr(fx.submitCreateBody(`{"model":"customer-video","content":[{"type":"text","text":"A landscape"}],"duration":4}`), &created))
	require.NotEmpty(t, created.ID)
	require.NotEqual(t, upstreamID, created.ID)
	require.Equal(t, upstreamID, created.ArkTaskID)
	var sent struct{ Model string }
	require.NoError(t, common.Unmarshal(fx.createRequestBody(), &sent))
	require.Equal(t, "sdan-2.5-flash-tdapi", sent.Model)

	read := func(path string, target any) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer sk-"+strings.Repeat("f", 32))
		w := httptest.NewRecorder()
		fx.engine.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), target))
	}
	var single dto.ModelArkVideoTask
	var list dto.ModelArkVideoTaskList
	read(base+"/"+created.ID, &single)
	assert.Nil(t, single.UpstreamTaskID)
	assert.Nil(t, single.ExecutionExpiresAfter)
	assert.Nil(t, single.OutputFormat)
	assert.Nil(t, single.Usage.ToolUsage)
	fx.queryBodyRes.Store(`{"id":"cgt-flash-alias","status":"succeeded","upstream_task_id":"observation-id","execution_expires_after":0,"output_format":"mov","content":{"video_url":"https://fixture.example/video.mp4"},"usage":{"completion_tokens":20,"tool_usage":{"web_search":0}}}`)
	fx.pollOnce(created.ID)
	read(base+"/"+created.ID, &single)
	read(base, &list)
	require.Len(t, list.Items, 1)
	for _, task := range []*dto.ModelArkVideoTask{&single, list.Items[0]} {
		assert.Equal(t, created.ID, task.ID)
		assert.Equal(t, "customer-video", task.Model)
		assert.Equal(t, upstreamID, task.ArkTaskID)
		assert.Equal(t, common.GetPointer("observation-id"), task.UpstreamTaskID)
		assert.Equal(t, common.GetPointer(0), task.ExecutionExpiresAfter)
		assert.Equal(t, common.GetPointer("mov"), task.OutputFormat)
		assert.Equal(t, &dto.ModelArkVideoToolUsage{WebSearch: 0}, task.Usage.ToolUsage)
	}
}
