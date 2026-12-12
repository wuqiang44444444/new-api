package controller

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const jdVideoTasks = "/api/v3/contents/generations/tasks"

func jdVideoRequest(fx *seedanceFundsFixture, method, path, body string) *httptest.ResponseRecorder {
	return jdVideoRequestWithKey(fx, method, path, body, "")
}
func jdVideoRequestWithKey(fx *seedanceFundsFixture, method, path, body, key string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	req.Header.Set("Authorization", "Bearer sk-"+strings.Repeat("f", 32))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Trace-Id", "client-test-trace")
	rec := httptest.NewRecorder()
	fx.engine.ServeHTTP(rec, req)
	return rec
}

func TestJDDeleteReceiptAndFunding(t *testing.T) {
	for _, tc := range []struct {
		name, status, receipt string
		httpStatus, want      int
	}{
		{"queued", "queued", "{}", 200, 200},
		{"success during preflight", "succeeded", "{}", 200, 200},
		{"running rejection", "running", `{"error":{"code":"InvalidState","message":"cannot delete cgt-fixture"}}`, 400, 400},
		{"cancelled rejection", "cancelled", `{"error":{"code":"InvalidState"}}`, 409, 409},
		{"ambiguous receipt", "running", "null", 200, 503},
		{"temporary failure", "running", "", 503, 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := seedanceDraftFixture(t, dto.VideoUpstreamProtocolJDCloudModelArkV3, "sdan-2.5-ry")
			var deletes atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method {
				case "DELETE":
					assert.Equal(t, "/v1/task/contents/generations/tasks/cgt-fixture", r.URL.Path)
					assert.Equal(t, "client-test-trace", r.Header.Get("Trace-Id"))
					assert.NotContains(t, r.Header.Get("Authorization"), strings.Repeat("f", 32))
					deletes.Add(1)
					w.WriteHeader(tc.httpStatus)
					_, _ = w.Write([]byte(tc.receipt))
				case "POST":
					assert.Equal(t, "client-test-trace", r.Header.Get("Trace-Id"))
					fx.server.Config.Handler.ServeHTTP(w, r)
				default:
					assert.Empty(t, r.Header.Get("Trace-Id"))
					fx.server.Config.Handler.ServeHTTP(w, r)
				}
			}))
			t.Cleanup(upstream.Close)
			require.NoError(t, fx.db.Model(&model.Channel{}).Where("id = ?", fx.channelID).Update("base_url", upstream.URL).Error)
			fx.engine.DELETE(jdVideoTasks+"/:task_id", middleware.TokenAuth(), ModelArkVideoDelete)
			fx.createBodyRes.Store(`{"id":"cgt-fixture"}`)
			r := jdVideoRequest(fx, "POST", jdVideoTasks, `{"model":"customer-video","duration":4,"content":[{"type":"text","text":"Landscape"}],"generate_audio":false,"seed":0,"bitrate_mode":null}`)
			require.Equal(t, 200, r.Code, r.Body.String())
			var created dto.ModelArkVideoCreated
			require.NoError(t, common.Unmarshal(r.Body.Bytes(), &created))
			require.Equal(t, "cgt-fixture", created.ArkTaskID)
			var wire map[string]any
			require.NoError(t, common.Unmarshal(fx.createRequestBody(), &wire))
			assert.Contains(t, wire, "bitrate_mode")
			assert.Nil(t, wire["bitrate_mode"])
			assert.Equal(t, false, wire["generate_audio"])
			assert.EqualValues(t, 0, wire["seed"])
			fx.queryBodyRes.Store(fmt.Sprintf(`{"id":"cgt-fixture","status":%q,"execution_expires_after":0,"output_format":"mov","upstream_task_id":"separate-id"}`, tc.status))
			if tc.status == "succeeded" {
				fx.queryBodyRes.Store(seedanceDraftResult("cgt-fixture", "720p", "", 100))
			}
			held := fx.userQuota()
			path := jdVideoTasks + "/" + created.ID
			// The same public ID in another application cannot reach the provider.
			unauthorized := httptest.NewRecorder()
			scoped, _ := gin.CreateTestContext(unauthorized)
			scoped.Request = httptest.NewRequest("DELETE", path, nil)
			scoped.Set("id", fx.userID)
			scoped.Set("token_id", fx.loadTask(created.ID).AppID+1)
			scoped.Params = gin.Params{{Key: "task_id", Value: created.ID}}
			ModelArkVideoDelete(scoped)
			require.Equal(t, 404, unauthorized.Code)
			require.Zero(t, deletes.Load())

			r = jdVideoRequest(fx, "DELETE", path, "")
			require.Equal(t, tc.want, r.Code, r.Body.String())
			require.EqualValues(t, 1, deletes.Load())
			task := fx.loadTask(created.ID)
			switch tc.status {
			case "succeeded":
				assert.NotZero(t, task.ClientDeletedAt)
				assert.EqualValues(t, model.TaskStatusSuccess, task.Status)
				assert.Equal(t, model.TaskBillingStateSettled, task.BillingState)
				assert.Less(t, fx.userQuota(), seedanceFundsInitialQuota)
				assert.Equal(t, 404, jdVideoRequest(fx, "DELETE", path, "").Code)
			case "cancelled":
				assert.Zero(t, task.ClientDeletedAt)
				assert.EqualValues(t, model.TaskStatusCancelled, task.Status)
				assert.Equal(t, seedanceFundsInitialQuota, fx.userQuota())
			default:
				assert.Equal(t, held, fx.userQuota())
				assert.Zero(t, task.ClientDeletedAt)
				if tc.want == 400 {
					assert.Contains(t, r.Body.String(), "InvalidState")
					assert.NotContains(t, r.Body.String(), "cgt-fixture")
					fx.queryStatus.Store(404)
					fx.queryBodyRes.Store(`{"error":{"message":"not found"}}`)
					fx.pollOnce(created.ID)
					assert.Equal(t, held, fx.userQuota())
					assert.Equal(t, task.Status, fx.loadTask(created.ID).Status)
					return
				}
				repeat := jdVideoRequest(fx, "DELETE", path, "")
				if tc.want == 200 {
					assert.JSONEq(t, "{}", repeat.Body.String())
				} else {
					assert.Equal(t, 409, repeat.Code)
				}
				assert.EqualValues(t, 1, deletes.Load())
				before := constant.TaskPollMaxFailures
				constant.TaskPollMaxFailures = 1
				t.Cleanup(func() { constant.TaskPollMaxFailures = before })
				for _, code := range []int32{400, 404} {
					fx.queryStatus.Store(code)
					fx.queryBodyRes.Store(`{"error":{"message":"not found"}}`)
					fx.pollOnce(created.ID)
					assert.Equal(t, held, fx.userQuota())
					assert.Equal(t, task.Status, fx.loadTask(created.ID).Status)
				}
				for _, candidate := range model.GetTimedOutUnfinishedTasks(task.SubmitTime+1, 100) {
					assert.NotEqual(t, task.ID, candidate.ID)
				}
				// A stale poll read before DELETE cannot win even after the timeout.
				stale := task
				stale.CancellationState = ""
				stale.Status = model.TaskStatusFailure
				won, err := stale.UpdateAfterUnconfirmedObservation(task.Status)
				require.NoError(t, err)
				assert.False(t, won)
				// The review list derives its deadline from the stored DELETE request,
				// so a fresh process sees it even if the original caller lost the receipt.
				items, err := model.ListTaskUsageRecovery(true, 0, 10)
				require.NoError(t, err)
				require.Empty(t, items)
				started := model.GetDBTimestamp() - model.TaskUsageCheckWindowSeconds - 1
				require.NoError(t, fx.db.Model(&model.Task{}).Where("id = ?", task.ID).UpdateColumn("cancellation_requested_at", started).Error)
				for _, reviewOnly := range []bool{true, false} {
					items, err = model.ListTaskUsageRecovery(reviewOnly, 0, 10)
					require.NoError(t, err)
					require.Len(t, items, 1)
					assert.Equal(t, created.ID, items[0].TaskID)
					assert.Equal(t, "jd_task_outcome_unconfirmed", items[0].LastError)
					assert.Equal(t, started+model.TaskUsageCheckWindowSeconds, items[0].ReviewAt)
					assert.Equal(t, task.Quota, items[0].HeldQuota)
				}
				assert.Equal(t, held, fx.userQuota())
				assert.EqualValues(t, 1, deletes.Load())
				// A later authoritative cancellation settles through the existing ledger.
				fx.queryStatus.Store(200)
				fx.queryBodyRes.Store(`{"id":"cgt-fixture","status":"cancelled"}`)
				fx.pollOnce(created.ID)
				assert.Equal(t, seedanceFundsInitialQuota, fx.userQuota())
				items, err = model.ListTaskUsageRecovery(true, 0, 10)
				require.NoError(t, err)
				assert.Empty(t, items)
			}
		})
	}
}

func TestModelArkListDefaultAndLargePage(t *testing.T) {
	fx := seedanceDraftFixture(t, dto.VideoUpstreamProtocolJDCloudModelArkV3, "sdan-2.5-ry")
	fx.engine.GET(jdVideoTasks, middleware.VideoTaskReadTokenAuth(), ModelArkVideoList)
	publicID := decodeSeedanceFundsCreateID(t, fx.submitCreate())
	one := fx.loadTask(publicID)
	for i := 1; i <= 20; i++ {
		task := one
		task.ID = 0
		task.TaskID = fmt.Sprintf("fixture-%d", i)
		require.NoError(t, fx.db.Create(&task).Error)
	}
	for _, tc := range []struct {
		query string
		count int
	}{{"", 20}, {"?page_num=2", 1}, {"?page_num=" + strconv.Itoa(math.MaxInt) + "&page_size=500", 0}, {"?page_size=3", 3}} {
		r := jdVideoRequest(fx, "GET", jdVideoTasks+tc.query, "")
		require.Equal(t, 200, r.Code, r.Body.String())
		var list dto.ModelArkVideoTaskList
		require.NoError(t, common.Unmarshal(r.Body.Bytes(), &list))
		assert.EqualValues(t, 21, list.Total)
		assert.NotNil(t, list.Items)
		assert.Len(t, list.Items, tc.count)
	}
}

func TestJDSeedAndToolsOnGetAndList(t *testing.T) {
	const tools = `[{"type":"web_search"},{"extension":{"id":9007199254740993}}]`
	for _, tc := range []struct{ name, fields, seed, tools string }{
		{"zero and tools", `,"seed":0,"tools":` + tools, "0", tools},
		{"both absent", "", "", ""},
		{"only seed", `,"seed":42`, "42", ""},
		{"empty tools", `,"tools":[]`, "", "[]"},
		{"null tools", `,"tools":null`, "", "null"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := seedanceDraftFixture(t, dto.VideoUpstreamProtocolJDCloudModelArkV3, "sdan-2.5-ry")
			fx.engine.GET(jdVideoTasks+"/:task_id", middleware.VideoTaskReadTokenAuth(), ModelArkVideoGet)
			fx.engine.GET(jdVideoTasks, middleware.VideoTaskReadTokenAuth(), ModelArkVideoList)
			id := decodeSeedanceFundsCreateID(t, fx.submitCreate())
			fx.queryBodyRes.Store(seedanceDraftResult("prov-task-1", "720p", tc.fields, 100))
			fx.pollOnce(id)

			single := jdVideoRequest(fx, http.MethodGet, jdVideoTasks+"/"+id, "")
			list := jdVideoRequest(fx, http.MethodGet, jdVideoTasks, "")
			require.Equal(t, http.StatusOK, single.Code)
			require.Equal(t, http.StatusOK, list.Code)
			var page struct{ Items []common.RawMessage }
			require.NoError(t, common.Unmarshal(list.Body.Bytes(), &page))
			require.Len(t, page.Items, 1)
			for _, body := range [][]byte{single.Body.Bytes(), page.Items[0]} {
				var fields map[string]common.RawMessage
				require.NoError(t, common.Unmarshal(body, &fields))
				require.Equal(t, `"succeeded"`, string(fields["status"]))
				assert.Equal(t, tc.seed, string(fields["seed"]))
				assert.Equal(t, tc.tools, string(fields["tools"]))
			}
		})
	}
}

func TestViduIgnoresJDTraceAndRetainsDeleteContract(t *testing.T) {
	fx := seedanceDraftFixture(t, dto.VideoUpstreamProtocolViduModelArkV3, "viduq3.1-drama-std")
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Empty(t, r.Header.Get("Trace-Id"))
		assert.Equal(t, http.MethodPost, r.Method)
		fx.server.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(provider.Close)
	require.NoError(t, fx.db.Model(&model.Channel{}).Where("id = ?", fx.channelID).Update("base_url", provider.URL).Error)
	fx.engine.DELETE(jdVideoTasks+"/:task_id", middleware.TokenAuth(), ModelArkVideoDelete)
	fx.engine.GET(jdVideoTasks+"/:task_id", middleware.VideoTaskReadTokenAuth(), ModelArkVideoGet)
	r := jdVideoRequest(fx, "POST", jdVideoTasks, `{"model":"customer-video","content":[{"type":"text","text":"Landscape"}],"duration":4}`)
	require.Equal(t, 200, r.Code, r.Body.String())
	id := decodeSeedanceFundsCreateID(t, r.Body.String())
	task := fx.loadTask(id)
	require.NoError(t, fx.db.Model(&model.Task{}).Where("id = ?", task.ID).Update("data", []byte(`{"upstream_task_id":"private","execution_expires_after":1,"output_format":"mp4","seed":0,"tools":[]}`)).Error)
	r = jdVideoRequest(fx, "GET", jdVideoTasks+"/"+id, "")
	require.Equal(t, 200, r.Code)
	var projection map[string]any
	require.NoError(t, common.Unmarshal(r.Body.Bytes(), &projection))
	for _, key := range []string{"ark_task_id", "upstream_task_id", "execution_expires_after", "output_format", "seed", "tools"} {
		assert.NotContains(t, projection, key)
	}
	assert.Contains(t, projection["usage"], "tool_usage")
	r = jdVideoRequest(fx, "DELETE", jdVideoTasks+"/"+id, "")
	assert.Equal(t, 409, r.Code)
	assert.Contains(t, r.Body.String(), "cancellation_unsupported")
	assert.EqualValues(t, 1, calls.Load())
}

func TestJDDeleteRacingSuccessfulPoll(t *testing.T) {
	fx := seedanceDraftFixture(t, dto.VideoUpstreamProtocolJDCloudModelArkV3, "sdan-2.5-ry")
	started, release := make(chan struct{}), make(chan struct{})
	var deletes atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "DELETE" {
			fx.server.Config.Handler.ServeHTTP(w, r)
			return
		}
		if deletes.Add(1) == 1 {
			close(started)
			<-release
		}
		_, _ = w.Write([]byte("{}"))
	}))
	defer upstream.Close()
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	require.NoError(t, fx.db.Model(&model.Channel{}).Where("id = ?", fx.channelID).Update("base_url", upstream.URL).Error)
	fx.engine.DELETE(jdVideoTasks+"/:task_id", middleware.TokenAuth(), ModelArkVideoDelete)
	id := decodeSeedanceFundsCreateID(t, fx.submitCreate())
	path := jdVideoTasks + "/" + id
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- jdVideoRequest(fx, "DELETE", path, "") }()
	select {
	case <-started:
	case result := <-done:
		t.Fatalf("expected an upstream DELETE, got HTTP %d", result.Code)
	case <-time.After(5 * time.Second):
		t.Fatal("upstream did not receive DELETE")
	}
	duplicate := jdVideoRequest(fx, "DELETE", path, "")
	assert.Equal(t, 409, duplicate.Code)
	assert.EqualValues(t, 1, deletes.Load())
	fx.queryBodyRes.Store(seedanceDraftResult("prov-task-1", "720p", "", 100))
	fx.pollOnce(id)
	settledQuota := fx.userQuota()
	require.Less(t, settledQuota, seedanceFundsInitialQuota)
	unblock()
	require.Equal(t, 200, (<-done).Code)
	saved := fx.loadTask(id)
	assert.EqualValues(t, model.TaskStatusSuccess, saved.Status)
	assert.Equal(t, model.TaskBillingStateSettled, saved.BillingState)
	assert.Zero(t, saved.ClientDeletedAt)
	assert.Equal(t, settledQuota, fx.userQuota())
	require.Equal(t, 200, jdVideoRequest(fx, "DELETE", path, "").Code)
	assert.NotZero(t, fx.loadTask(id).ClientDeletedAt)
	assert.EqualValues(t, 2, deletes.Load())
	assert.Equal(t, settledQuota, fx.userQuota())
}

func TestJDDeleteRequiresUsageAndHidesWhenSettled(t *testing.T) {
	for _, settleInFlight := range []bool{false, true} {
		t.Run(fmt.Sprintf("settle_during_delete_%t", settleInFlight), func(t *testing.T) {
			fx := seedanceDraftFixture(t, dto.VideoUpstreamProtocolJDCloudModelArkV3, "sdan-2.5-ry")
			var deletes atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodDelete {
					fx.server.Config.Handler.ServeHTTP(w, r)
					return
				}
				deletes.Add(1)
				if settleInFlight {
					service.ReconcileTaskBilling(r.Context(), 10)
				}
				_, _ = w.Write([]byte("{}"))
			}))
			t.Cleanup(provider.Close)
			require.NoError(t, fx.db.Model(&model.Channel{}).Where("id = ?", fx.channelID).Update("base_url", provider.URL).Error)
			fx.engine.DELETE(jdVideoTasks+"/:task_id", middleware.TokenAuth(), ModelArkVideoDelete)
			fx.engine.GET(jdVideoTasks+"/:task_id", middleware.VideoTaskReadTokenAuth(), ModelArkVideoGet)
			fx.engine.GET(jdVideoTasks, middleware.VideoTaskReadTokenAuth(), ModelArkVideoList)
			id := decodeSeedanceFundsCreateID(t, fx.submitCreate())
			held := fx.userQuota()
			path := jdVideoTasks + "/" + id
			fx.queryBodyRes.Store(`{"id":"prov-task-1","status":"succeeded","content":{"video_url":"https://fixture.example/video.mp4"}}`)
			for _, code := range []int32{200, 404} {
				fx.queryStatus.Store(code)
				r := jdVideoRequest(fx, "DELETE", path, "")
				require.Equal(t, 409, r.Code, r.Body.String())
				assert.Contains(t, r.Body.String(), "delete_awaiting_usage")
				require.Zero(t, deletes.Load())
				saved := fx.loadTask(id)
				assert.Equal(t, model.TaskBillingStateAwaitingUsage, saved.BillingState)
				assert.Empty(t, saved.CancellationState)
				assert.Zero(t, saved.ClientDeletedAt)
				assert.Equal(t, held, fx.userQuota())
			}
			// Accepted statement evidence is durable before the funds worker settles.
			tokens := 100
			_, err := model.ReviewTaskUsage(id, 1, "fixture-statement", &tokens, nil)
			require.NoError(t, err)
			r := jdVideoRequest(fx, "DELETE", path, "")
			require.Equal(t, 200, r.Code, r.Body.String())
			if !settleInFlight {
				require.Zero(t, fx.loadTask(id).ClientDeletedAt)
				service.ReconcileTaskBilling(context.Background(), 10)
			}
			saved := fx.loadTask(id)
			require.Equal(t, model.TaskBillingStateSettled, saved.BillingState)
			assert.NotZero(t, saved.ClientDeletedAt)
			assert.Equal(t, 404, jdVideoRequest(fx, "GET", path, "").Code)
			r = jdVideoRequest(fx, "GET", jdVideoTasks, "")
			require.Equal(t, 200, r.Code)
			assert.JSONEq(t, `{"total":0,"items":[]}`, r.Body.String())
			assert.EqualValues(t, 1, deletes.Load())
			assert.Equal(t, seedanceFundsInitialQuota-saved.Quota, fx.userQuota())
			assert.Positive(t, saved.Quota)
		})
	}
}
