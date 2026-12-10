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
			require.Len(t, work, 1)
			require.Equal(t, hostedPart, work[0].Part)
			ctx, _ := newVideoResultDeliveryContext(http.MethodGet, "http://gateway.test/tasks")
			pending := projectModelArkVideoTask(ctx, task).Content
			if tc.directMain {
				assert.Equal(t, official, pending.VideoURL)
				assert.Empty(t, pending.LastFrameURL)
			} else {
				assert.Empty(t, pending.VideoURL)
				assert.Equal(t, official, pending.LastFrameURL)
			}
			done, err := model.FinishVideoResultObjectReady(work[0].ID, "worker", model.VideoResultStorageLocation{Backend: "s3", Endpoint: endpoint, Bucket: "video-bucket"}, "videos/object", "video/mp4", 100, common.GetTimestamp())
			require.NoError(t, err)
			require.True(t, done)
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

func TestExpiredOfficialResultIsGoneWithoutChangingGeneration(t *testing.T) {
	setupVideoResultDeliveryTest(t)
	task := newVideoResultDeliveryTask(t, "expired-official", common.GetTimestamp())
	task.PrivateData.AllowOfficialVideoResult = true
	task.PrivateData.ResultURL = "https://ark-acg-cn-beijing.tos-cn-beijing.volces.com/v?X-Tos-Date=20200101T000000Z&X-Tos-Expires=60"
	const frame = "https://ark-acg-cn-beijing.tos-cn-beijing.volces.com/frame.jpg"
	task.Data = []byte(fmt.Sprintf(`{"content":{"last_frame_url":%q}}`, frame))
	require.NoError(t, model.RegisterVideoResultObjects(task, model.VideoTaskResultParts(task)))
	c, w := newVideoResultDeliveryContext(http.MethodGet, "http://gateway.test/content")
	result := projectModelArkVideoTask(c, task)
	assert.Equal(t, "succeeded", result.Status)
	assert.Equal(t, "unavailable", result.Content.DeliveryStatus)
	assert.Empty(t, result.Content.VideoURL)
	assert.Equal(t, frame, result.Content.LastFrameURL)
	require.True(t, serveVideoResultDelivery(c, task))
	assert.Equal(t, 410, w.Code)
	assert.Empty(t, w.Header().Get("Location"))

	c, w = newVideoResultDeliveryContext(http.MethodGet, "http://gateway.test/content?part=last_frame")
	require.True(t, serveVideoResultDelivery(c, task))
	assert.Equal(t, http.StatusFound, w.Code)
	assert.Equal(t, frame, w.Header().Get("Location"))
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
	assert.Equal(t, model.TaskVideoResultStatusOfficial, rows[0].Status)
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
