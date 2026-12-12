package controller

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSeedanceOfficialDeliveryByResultAddress(t *testing.T) {
	endpoint := setupVideoResultDeliveryTest(t)
	const official = "https://ark-acg-cn-beijing.tos-cn-beijing.volces.com/output%2Fresult.mp4?z=2&a=1"
	const ordinary = "https://prod-ss-vidu.s3.oss-cn-beijing.aliyuncs.com/video.mp4"
	for _, tc := range []struct {
		name        string
		protocol    dto.VideoUpstreamProtocol
		main, frame string
		directMain  bool
	}{
		{"JD-official", dto.VideoUpstreamProtocolJDCloudModelArkV3, official, ordinary, true},
		{"JD-other", dto.VideoUpstreamProtocolJDCloudModelArkV3, ordinary, official, false},
		{"Vidu-other", dto.VideoUpstreamProtocolViduModelArkV3, ordinary, official, false},
		{"Vidu-official", dto.VideoUpstreamProtocolViduModelArkV3, official, ordinary, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := newVideoResultDeliveryTask(t, tc.name, common.GetTimestamp())
			task.PrivateData.AllowOfficialVideoResult = true
			task.PrivateData.VideoUpstreamProtocol = tc.protocol
			task.PrivateData.ResultURL = tc.main
			task.Data = []byte(fmt.Sprintf(`{"content":{"last_frame_url":%q}}`, tc.frame))
			require.NoError(t, model.DB.Save(task).Error)
			service.RegisterVideoResultTransfer(t.Context(), task)
			service.RegisterVideoResultTransfer(t.Context(), task)
			hostedPart := model.TaskVideoResultPartVideo
			if tc.directMain {
				hostedPart = model.TaskVideoResultPartLastFrame
			}
			work, err := model.ClaimVideoResultObjects(5, "worker", common.GetTimestamp(), 100)
			require.NoError(t, err)
			require.Len(t, work, 2)
			ctx, _ := newVideoResultDeliveryContext(http.MethodGet, "http://gateway.test/tasks")
			pending := projectModelArkVideoTask(ctx, task).Content
			if tc.directMain {
				assert.Equal(t, official, pending.VideoURL)
				assert.Empty(t, pending.LastFrameURL)
			} else {
				assert.Empty(t, pending.VideoURL)
				assert.Equal(t, official, pending.LastFrameURL)
			}
			for _, row := range work {
				done, err := model.FinishVideoResultObjectReady(row.ID, "worker", model.VideoResultStorageLocation{Backend: "s3", Endpoint: endpoint, Bucket: "video-bucket"}, "videos/"+row.Part, "video/mp4", 100, common.GetTimestamp())
				require.NoError(t, err)
				require.True(t, done)
			}
			ready := projectModelArkVideoTask(ctx, task).Content
			assert.Equal(t, "ready", ready.DeliveryStatus)
			for _, entry := range []struct{ part, url string }{{"video", ready.VideoURL}, {"last_frame", ready.LastFrameURL}} {
				target := "http://gateway.test/content"
				if entry.part == "last_frame" {
					target += "?part=last_frame"
				}
				c, w := newVideoResultDeliveryContext(http.MethodGet, target)
				require.True(t, serveVideoResultDelivery(c, task))
				require.Equal(t, 302, w.Code)
				if entry.part == hostedPart {
					assert.Contains(t, entry.url, endpoint)
					assert.Contains(t, w.Header().Get("Location"), endpoint)
				} else {
					assert.Equal(t, official, entry.url)
					assert.Equal(t, official, w.Header().Get("Location"))
				}
			}
		})
	}
}

func TestOfficialVideoResultWindow(t *testing.T) {
	endpoint := setupVideoResultDeliveryTest(t)
	const now int64 = 1800000000
	const original = "https://ark-acg-cn-beijing.tos-cn-beijing.volces.com/v?X-Tos-Date=20200101T000000Z&X-Tos-Expires=60"
	const frame = "https://ark-acg-cn-beijing.tos-cn-beijing.volces.com/frame.jpg"
	for _, tc := range []struct {
		name     string
		finished int64
		direct   bool
	}{
		{"at_completion", now, true},
		{"last_second", now - 86399, true},
		{"at_cutoff", now - 86400, false},
		{"after_cutoff", now - 86401, false},
		{"missing", 0, false},
		{"future", now + 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := newVideoResultDeliveryTask(t, "task_window_"+tc.name, tc.finished)
			task.PrivateData.AllowOfficialVideoResult = true
			task.PrivateData.ResultURL = original
			task.Data = []byte(fmt.Sprintf(`{"content":{"last_frame_url":%q}}`, frame))
			require.NoError(t, model.DB.Save(task).Error)
			for _, part := range model.VideoTaskResultParts(task) {
				insertVideoResultReadyRow(t, endpoint, task.TaskID, part, "videos/"+part)
			}
			c, _ := newVideoResultDeliveryContext(http.MethodGet, "/tasks")
			c.Set(videoResultDeliveryTimeKey, now)
			result := projectModelArkVideoTask(c, task)
			assert.Equal(t, "succeeded", result.Status)
			require.NotNil(t, result.Content)
			assert.Equal(t, "ready", result.Content.DeliveryStatus)
			for _, p := range []struct{ suffix, raw, projected, key string }{
				{"", original, result.Content.VideoURL, "video"},
				{"?part=last_frame", frame, result.Content.LastFrameURL, "last_frame"},
			} {
				c, w := newVideoResultDeliveryContext(http.MethodGet, "/content"+p.suffix)
				c.Set(videoResultDeliveryTimeKey, now)
				require.True(t, serveVideoResultDelivery(c, task))
				require.Equal(t, http.StatusFound, w.Code)
				for _, actual := range []string{p.projected, w.Header().Get("Location")} {
					if tc.direct {
						assert.Equal(t, p.raw, actual)
					} else {
						assert.Contains(t, actual, endpoint+"/video-bucket/videos/"+p.key)
						assert.Contains(t, actual, "X-Amz-Expires=86400")
					}
				}
			}
		})
	}
}

func TestOfficialVideoResultCopyStateOnlyMattersAfterWindow(t *testing.T) {
	setupVideoResultDeliveryTest(t)
	for _, tc := range []struct {
		state, delivery string
		code            int
	}{
		{"official_direct", "unavailable", 410},
		{model.TaskVideoResultStatusPending, "preparing", 409},
		{model.TaskVideoResultStatusTransferring, "preparing", 409},
		{model.TaskVideoResultStatusUnavailable, "unavailable", 410},
		{model.TaskVideoResultStatusReady, "preparing", 503}, // wrong storage location
	} {
		t.Run(tc.state, func(t *testing.T) {
			task := newVideoResultDeliveryTask(t, "task_copy_"+tc.state, common.GetTimestamp())
			task.PrivateData.AllowOfficialVideoResult = true
			task.PrivateData.ResultURL = "https://ark-acg-cn-beijing.tos-cn-beijing.volces.com/v"
			require.NoError(t, model.DB.Save(task).Error)
			row := model.TaskVideoResultObject{TaskID: task.TaskID, Part: model.TaskVideoResultPartVideo, UserID: task.UserId, AppID: task.AppID, Status: tc.state}
			require.NoError(t, model.DB.Create(&row).Error)
			if tc.state == "official_direct" {
				service.RegisterVideoResultTransfer(t.Context(), task)
				work, err := model.ClaimVideoResultObjects(1, "worker", common.GetTimestamp(), 100)
				require.NoError(t, err)
				assert.Empty(t, work)
			}
			for _, age := range []int64{86399, 86400} {
				c, w := newVideoResultDeliveryContext(http.MethodGet, "/content")
				c.Set(videoResultDeliveryTimeKey, task.FinishTime+age)
				result := projectModelArkVideoTask(c, task)
				require.True(t, serveVideoResultDelivery(c, task))
				assert.Equal(t, "succeeded", result.Status)
				if age < 86400 {
					assert.Equal(t, "ready", result.Content.DeliveryStatus)
					assert.Equal(t, task.PrivateData.ResultURL, result.Content.VideoURL)
					assert.Equal(t, 302, w.Code)
					assert.Equal(t, task.PrivateData.ResultURL, w.Header().Get("Location"))
				} else {
					assert.Equal(t, tc.delivery, result.Content.DeliveryStatus)
					assert.Empty(t, result.Content.VideoURL)
					assert.Equal(t, tc.code, w.Code)
					assert.Empty(t, w.Header().Get("Location"))
				}
			}
			rows, err := model.ListVideoResultObjects(task.TaskID)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			assert.Equal(t, tc.state, rows[0].Status)
		})
	}
}

func TestViduCompatibilityQueryUsesAuthorizedDelivery(t *testing.T) {
	endpoint := setupVideoResultDeliveryTest(t)
	task := newVideoResultDeliveryTask(t, "task_vidu_compat", common.GetTimestamp())
	const upstream = "https://prod-ss-vidu.s3.oss-cn-beijing.aliyuncs.com/result.mp4?token=private-marker"
	task.PrivateData.ResultURL = upstream
	task.PrivateData.AllowOfficialVideoResult = true
	task.PrivateData.VideoUpstreamProtocol = dto.VideoUpstreamProtocolViduModelArkV3
	task.Data = []byte(fmt.Sprintf(`{"content":{"video_url":%q}}`, upstream))
	require.NoError(t, model.DB.Save(task).Error)
	service.RegisterVideoResultTransfer(t.Context(), task)
	path := "/v1/videos/" + task.TaskID
	for _, stage := range []string{"pending", "ready", "deleted"} {
		t.Run(stage, func(t *testing.T) {
			want := http.StatusConflict
			switch stage {
			case "ready":
				rows, err := model.ClaimVideoResultObjects(1, "worker", common.GetTimestamp(), 100)
				require.NoError(t, err)
				require.Len(t, rows, 1)
				won, err := model.FinishVideoResultObjectReady(rows[0].ID, "worker", model.VideoResultStorageLocation{Backend: "s3", Endpoint: endpoint, Bucket: "video-bucket"}, "videos/test", "video/mp4", 100, common.GetTimestamp())
				require.NoError(t, err)
				require.True(t, won)
				want = http.StatusFound
			case "deleted":
				require.NoError(t, model.DB.Model(task).Update("client_deleted_at", common.GetTimestamp()).Error)
				want = http.StatusNotFound
			}
			c, w := newVideoResultDeliveryContext(http.MethodGet, path)
			c.Set("relay_mode", relayconstant.RelayModeVideoFetchByID)
			c.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
			RelayTaskFetch(c)
			require.Equal(t, http.StatusOK, w.Code)
			var video struct {
				Metadata struct {
					URL string `json:"url"`
				} `json:"metadata"`
			}
			require.NoError(t, common.Unmarshal(w.Body.Bytes(), &video))
			assert.NotContains(t, w.Body.String(), "private-marker")
			if stage == "deleted" {
				assert.Empty(t, video.Metadata.URL)
			} else {
				link, err := url.Parse(video.Metadata.URL)
				require.NoError(t, err)
				assert.Equal(t, path+"/content", link.Path)
			}
			c, w = newVideoResultDeliveryContext(http.MethodGet, path+"/content")
			c.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
			require.True(t, proxyLinkVideoContent(c))
			assert.Equal(t, want, w.Code)
			if stage == "ready" {
				assert.Contains(t, w.Header().Get("Location"), endpoint)
			} else {
				assert.Empty(t, w.Header().Get("Location"))
			}
		})
	}
}

// Exercise registration, full upstream GETs, signed S3 PUTs and both HEAD
// paths without contacting an external provider.
func TestOfficialVideoResultCopiesBeforeAnyQuery(t *testing.T) {
	endpoint := setupVideoResultDeliveryTest(t)
	allowPrivateTaskMediaTest(t)
	system_setting.GetFetchSetting().ApplyIPFilterForDomain = false
	const host = "ark-acg-cn-beijing.tos-cn-beijing.volces.com"
	task := newVideoResultDeliveryTask(t, "task_official_copy", common.GetTimestamp())
	task.PrivateData.AllowOfficialVideoResult = true
	task.PrivateData.VideoUpstreamProtocol = dto.VideoUpstreamProtocolJDCloudModelArkV3
	task.PrivateData.ResultURL = "https://" + host + "/video"
	task.Data = []byte(fmt.Sprintf(`{"content":{"last_frame_url":"https://%s/last_frame"}}`, host))
	require.NoError(t, model.DB.Save(task).Error)
	client := service.GetSSRFProtectedHTTPClient()
	prior := client.Transport
	t.Cleanup(func() { client.Transport = prior })
	var reads []string
	client.Transport = fetchModelsRoundTripper(func(request *http.Request) (*http.Response, error) {
		assert.Equal(t, host, request.URL.Host)
		assert.Equal(t, http.MethodGet, request.Method)
		assert.Empty(t, request.Header.Get("Authorization"))
		assert.Empty(t, request.Header.Get("Cookie"))
		w := httptest.NewRecorder()
		if request.Header.Get("Range") != "" {
			assert.Equal(t, "bytes=0-0", request.Header.Get("Range"))
			reads = append(reads, "metadata")
			w.Header().Set("Content-Range", "bytes 0-0/13")
			w.WriteHeader(http.StatusPartialContent)
		} else {
			reads = append(reads, request.URL.Path)
			_, _ = w.WriteString("payload-" + request.URL.Path[1:])
		}
		return w.Result(), nil
	})
	service.RegisterVideoResultTransfer(t.Context(), task)
	pass := service.RunVideoResultTransferPass(t.Context(), nil)
	require.Equal(t, 2, pass.Ready)
	assert.ElementsMatch(t, []string{"/video", "/last_frame"}, reads)
	service.RegisterVideoResultTransfer(t.Context(), task)
	assert.Zero(t, service.RunVideoResultTransferPass(t.Context(), nil).Attempted)
	for _, age := range []int64{0, 86400} {
		c, w := newVideoResultDeliveryContext(http.MethodHead, "/content")
		c.Request.Header.Set("Authorization", "Bearer customer")
		c.Set(videoResultDeliveryTimeKey, task.FinishTime+age)
		require.True(t, proxyLinkVideoTaskContent(c, task))
		c.Writer.WriteHeaderNow()
		assert.Empty(t, w.Body.String())
		if age == 0 {
			assert.Equal(t, 200, w.Code)
			assert.Equal(t, "13", w.Header().Get("Content-Length"))
		} else {
			require.Equal(t, 302, w.Code)
			require.Contains(t, w.Header().Get("Location"), endpoint+"/video-bucket/videos/tasks/"+task.TaskID+"/video")
			resp, err := http.Head(w.Header().Get("Location"))
			require.NoError(t, err)
			resp.Body.Close()
			assert.Equal(t, http.StatusOK, resp.StatusCode)
		}
	}
	assert.ElementsMatch(t, []string{"/video", "/last_frame", "metadata"}, reads)
}

func TestOfficialVideoResultHeadProbe(t *testing.T) {
	allowPrivateTaskMediaTest(t)
	for _, tc := range []struct {
		name           string
		upstream, want int
	}{
		{"range", 206, 200}, {"denied", 403, 410}, {"redirect", 302, 502}, {"timeout", 0, 502},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodGet, r.Method)
				assert.Equal(t, "bytes=0-0", r.Header.Get("Range"))
				assert.Empty(t, r.Header.Get("Authorization"))
				assert.Empty(t, r.Header.Get("Cookie"))
				if tc.upstream == 302 {
					w.Header().Set("Location", "/second")
					assert.Equal(t, "/first", r.URL.Path)
				}
				w.Header().Set("Content-Range", "bytes 0-0/12345")
				w.WriteHeader(tc.upstream)
			}))
			defer upstream.Close()
			c, w := newVideoResultDeliveryContext(http.MethodHead, "/content")
			c.Request.Header.Set("Authorization", "Bearer client-only")
			c.Request.Header.Set("Cookie", "session=client-only")
			if tc.name == "timeout" {
				ctx, cancel := context.WithDeadline(c.Request.Context(), time.Now().Add(-time.Second))
				defer cancel()
				c.Request = c.Request.WithContext(ctx)
			}
			serveOfficialVideoResultHead(c, upstream.URL+"/first")
			c.Writer.WriteHeaderNow()
			assert.Equal(t, tc.want, w.Code)
			if tc.want == 200 {
				assert.Equal(t, "12345", w.Header().Get("Content-Length"))
				assert.Empty(t, w.Header().Get("Content-Range"))
				assert.Empty(t, w.Body.String())
			}
		})
	}
}

func TestOfficialVideoResultDeliveredWithoutObjectStorage(t *testing.T) {
	setupVideoResultDeliveryTest(t)
	require.NoError(t, model.DB.Where("key = ?", system_setting.ObjectStorageSettingOptionKey).Delete(&model.Option{}).Error)
	model.NotifyObjectStorageSettingUpdate("")
	require.False(t, service.VideoResultDeliveryAvailable(t.Context()))
	task := newVideoResultDeliveryTask(t, "task_official_without_oss", common.GetTimestamp())
	task.PrivateData.AllowOfficialVideoResult = true
	task.PrivateData.VideoUpstreamProtocol = dto.VideoUpstreamProtocolJDCloudModelArkV3
	const original = "https://ark-acg-cn-beijing.tos-cn-beijing.volces.com/acg%2Fa.mp4?z=2&a=1"
	task.PrivateData.ResultURL = original
	require.NoError(t, model.DB.Save(task).Error)
	service.RegisterVideoResultTransfer(t.Context(), task)
	pass := service.RunVideoResultTransferPass(t.Context(), nil)
	assert.Zero(t, pass.Attempted)
	rows, err := model.ListVideoResultObjects(task.TaskID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, model.TaskVideoResultStatusPending, rows[0].Status)
	assert.Zero(t, rows[0].Attempts)
	assert.Empty(t, rows[0].ObjectKey)
	const tasksPath = "/api/v3/contents/generations/tasks"
	c, w := newVideoResultDeliveryContext(http.MethodGet, tasksPath+"/"+task.TaskID)
	c.Params = gin.Params{{Key: "task_id", Value: task.TaskID}}
	ModelArkVideoGet(c)
	require.Equal(t, http.StatusOK, w.Code)
	var item dto.ModelArkVideoTask
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &item))
	require.NotNil(t, item.Content)
	assert.Equal(t, "ready", item.Content.DeliveryStatus)
	assert.Equal(t, original, item.Content.VideoURL)
	c, w = newVideoResultDeliveryContext(http.MethodGet, tasksPath)
	ModelArkVideoList(c)
	require.Equal(t, http.StatusOK, w.Code)
	var list dto.ModelArkVideoTaskList
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list.Items, 1)
	assert.Equal(t, item.Content, list.Items[0].Content)
}
