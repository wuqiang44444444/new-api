package controller

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/clienterrlog"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	kitdto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSeedanceCreateRejectionReleasesHoldWithoutRetry(t *testing.T) {
	for _, tc := range []struct {
		name     string
		protocol kitdto.VideoUpstreamProtocol
		status   int
		body     string
		rejected bool
	}{
		{"TokenSave group permission", kitdto.VideoUpstreamProtocolTokenSaveMediaTaskV1, 403, `{"error":{"code":"group_model_permission_denied","message":"Model unavailable in current group"}}`, true},
		{"Vidu verified authentication rejection", kitdto.VideoUpstreamProtocolViduModelArkV3, 401, `{"code":401,"reason":"Unauthorized","message":"unauthorized","metadata":{"trace_id":"fixture"}}`, true},
		{"Vidu empty forbidden retains hold", kitdto.VideoUpstreamProtocolViduModelArkV3, 403, "", false},
		{"Vidu unverified parameter error retains hold", kitdto.VideoUpstreamProtocolViduModelArkV3, 400, `{"code":400,"reason":"InvalidParameter","message":"invalid task type"}`, false},
		{"Vidu conflicting task identity retains hold", kitdto.VideoUpstreamProtocolViduModelArkV3, 401, `{"code":401,"reason":"Unauthorized","message":"unauthorized","metadata":{"trace_id":"fixture","task_id":"opaque"}}`, false},
		{"official inactive key", kitdto.VideoUpstreamProtocolModelArkV3Volcengine, 401, `{"error":{"code":"AuthenticationError","message":"The API key status is not active."}}`, true},
		{"CMCC invalid key", kitdto.VideoUpstreamProtocolModelArkV3CMCC, 403, `{"message":"api key is invalid"}`, true},
		{"JD Cloud invalid parameter", kitdto.VideoUpstreamProtocolJDCloudModelArkV3, 400, `{"error":{"code":"InvalidParameter","message":"frames is not supported for model doubao-seedance-2-5. Request id: jd-fixture-request","param":"frames","type":"BadRequest"}}`, true},
		{"JD Cloud task type constraint", kitdto.VideoUpstreamProtocolJDCloudModelArkV3, 400, `{"error":{"code":"InvalidParameter.TaskTypeConstraint","message":"edit requires a reference video. Request id: jd-fixture-request","param":"omni_reference_task_type","type":"BadRequest"}}`, true},
		{"JD Cloud contradictory upstream ID", kitdto.VideoUpstreamProtocolJDCloudModelArkV3, 400, `{"upstream_id":"cgt-fixture","error":{"code":"InvalidParameter","message":"frames is not supported","param":"frames","type":"BadRequest"}}`, false},
		{"JD Cloud contradictory nested ID", kitdto.VideoUpstreamProtocolJDCloudModelArkV3, 400, `{"error":{"task_id":"cgt-fixture","code":"InvalidParameter","message":"frames is not supported","param":"frames","type":"BadRequest"}}`, false},
		{"conflicting task id retains hold", kitdto.VideoUpstreamProtocolTokenSaveMediaTaskV1, 403, `{"data":{"task_id":"provider-task-1"},"error":{"code":"group_model_permission_denied","message":"Model unavailable in current group"}}`, false},
		{"unverified server error retains hold", kitdto.VideoUpstreamProtocolModelArkV3Volcengine, 503, `{"error":{"code":"AuthenticationError","message":"Unavailable"}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service.InitHttpClient()
			previousDBType, previousLogType := common.MainDatabaseType(), common.LogDatabaseType()
			t.Cleanup(func() { common.SetDatabaseTypes(previousDBType, previousLogType) })
			events := []string{}
			db := setupTaskSubmissionDatabase(t, true, &events)

			seedPublishedSeedanceControllerArtifact(t)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(1)
			require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.Channel{}, &model.Log{}, &model.TaskCreateAttempt{}, &model.TaskCreateIdempotency{}, &model.UserSubscription{}))
			oldLog, oldCache, oldRedis, oldBatch, oldConsume := model.LOG_DB, common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled, common.LogConsumeEnabled
			t.Setenv("LOG_SQL_DSN", "")
			require.NoError(t, model.InitLogDB())
			model.LOG_DB = db
			common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled, common.LogConsumeEnabled = false, false, false, false
			t.Cleanup(func() {
				model.LOG_DB = oldLog
				common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled, common.LogConsumeEnabled = oldCache, oldRedis, oldBatch, oldConsume
			})
			saved := map[string]string{}
			require.NoError(t, config.GlobalConfig.SaveToDB(func(k, v string) error { saved[k] = v; return nil }))
			t.Cleanup(func() { require.NoError(t, config.GlobalConfig.LoadFromDB(saved)) })
			require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
				"billing_setting.billing_mode":           `{"customer-video":"tiered_expr"}`,
				"billing_setting.billing_expr":           `{"customer-video":"tier(\"fixed\", 0.0014)"}`,
				"task_billing_setting.preconsume_tokens": `{"customer-video":100000}`,
			}))
			user := model.User{Id: 8191, Username: "rejection-fixture", Quota: 10000, Status: common.UserStatusEnabled, Group: "default"}
			user.SetSetting(kitdto.UserSetting{BillingPreference: "wallet_only"})
			require.NoError(t, db.Create(&user).Error)
			token := model.Token{Id: 8191, UserId: user.Id, Key: strings.Repeat("r", 32), Status: common.TokenStatusEnabled, RemainQuota: 10000, ExpiredTime: -1, Group: "default"}
			require.NoError(t, db.Create(&token).Error)
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var attempt model.TaskCreateAttempt
				if !assert.NoError(t, db.First(&attempt).Error) {
					w.WriteHeader(500)
					return
				}
				assert.Equal(t, model.TaskCreateAttemptSending, attempt.Status)
				assert.Equal(t, model.TaskCreateAttemptBillingHeld, attempt.BillingHoldState)
				assert.Equal(t, 700, attempt.HeldQuota)
				body, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				if tc.protocol == kitdto.VideoUpstreamProtocolJDCloudModelArkV3 {
					assert.Equal(t, "/v1/task/contents/generations/tasks", r.URL.Path)
					assert.Contains(t, string(body), `"model":"sdan-2.5-ry"`)
					assert.Contains(t, string(body), `"frames":121`)
					assert.Contains(t, string(body), `"omni_reference_task_type":"edit"`)
					assert.Contains(t, string(body), `"bitrate_mode":"high"`)
					assert.Contains(t, string(body), `"camera_fixed":false`)
					assert.Contains(t, string(body), `"seed":0`)
					assert.Contains(t, string(body), `"tools":[]`)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			providerModel := "doubao-seedance-2-0-260128"
			if tc.protocol == kitdto.VideoUpstreamProtocolViduModelArkV3 {
				providerModel = "viduq3.1-drama-std"
			}
			if tc.protocol == kitdto.VideoUpstreamProtocolModelArkV3CMCC {
				providerModel = model.CMCCSeedance20ProviderModel
			}
			if tc.protocol == kitdto.VideoUpstreamProtocolJDCloudModelArkV3 {
				providerModel = "sdan-2.5-ry"
			}
			mapping, err := common.Marshal(map[string]string{"customer-video": providerModel})
			require.NoError(t, err)
			channel := model.Channel{Id: 8191, Type: constant.ChannelTypeSeedanceLink, Name: "rejection-fixture", Key: "provider-fixture-key", BaseURL: &server.URL, Status: common.ChannelStatusEnabled, Models: "customer-video", Group: "default", ModelMapping: common.GetPointer(string(mapping))}
			channel.SetOtherSettings(dto.ChannelOtherSettings{VideoUpstreamProtocol: tc.protocol})
			require.NoError(t, db.Create(&channel).Error)
			engine := gin.New()
			engine.Use(func(c *gin.Context) {
				clienterrlog.Recorder()(c)
				report, ok := clienterrlog.PeekReport(c.Request.Context())
				require.True(t, ok)
				if !tc.rejected {
					assert.Equal(t, "create_outcome_unknown", report.Reason)
					assert.Empty(t, report.Detail["provider_code"])
					return
				}
				assert.Equal(t, "video_submission", report.Stage)
				assert.Equal(t, "upstream_http", report.Reason)
				assert.Equal(t, strconv.Itoa(tc.status), report.Detail["upstream_status"])
				if tc.status == http.StatusUnauthorized {
					assert.Equal(t, "upstream_auth_error", report.PublicCode)
				}
			})
			engine.POST("/api/v3/contents/generations/tasks", middleware.TokenAuth(), middleware.TaskClientProtocol("modelark_v3"), middleware.TaskCreateResponseContract(), middleware.ModelArkVideoCreateConvert(), middleware.ResolveSeedanceChannel(), RelayTask)
			recorder := httptest.NewRecorder()
			input := `{"model":"customer-video","content":[{"type":"text","text":"A landscape"}],"duration":4,"resolution":"480p"}`
			if tc.protocol == kitdto.VideoUpstreamProtocolJDCloudModelArkV3 {
				input = `{"model":"customer-video","content":[{"type":"text","text":"A landscape"}],"frames":121,"resolution":"480p","seed":0,"camera_fixed":false,"tools":[],"omni_reference_task_type":"edit","bitrate_mode":"high"}`
			}
			request := httptest.NewRequest(http.MethodPost, "/api/v3/contents/generations/tasks", bytes.NewBufferString(input))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Authorization", "Bearer sk-"+token.Key)
			engine.ServeHTTP(recorder, request)
			require.Equal(t, int32(1), calls.Load(), recorder.Body.String())
			var attempt model.TaskCreateAttempt
			require.NoError(t, db.First(&attempt).Error)
			var count int64
			require.NoError(t, db.Model(&model.Task{}).Count(&count).Error)
			assert.Zero(t, count, "no trusted provider task ID means no Task")
			var finalUser model.User
			var finalToken model.Token
			require.NoError(t, db.First(&finalUser, user.Id).Error)
			require.NoError(t, db.First(&finalToken, token.Id).Error)
			if tc.rejected {
				wantStatus := tc.status
				if tc.status == http.StatusUnauthorized {
					wantStatus = http.StatusBadGateway
					assert.Contains(t, recorder.Body.String(), "upstream_auth_error")
				}
				assert.Equal(t, wantStatus, recorder.Code, recorder.Body.String())
				if tc.protocol == kitdto.VideoUpstreamProtocolJDCloudModelArkV3 {
					if tc.name == "JD Cloud task type constraint" {
						assert.Contains(t, recorder.Body.String(), `"code":"InvalidParameter.TaskTypeConstraint"`)
						assert.Contains(t, recorder.Body.String(), "edit requires a reference video")
					} else {
						assert.Contains(t, recorder.Body.String(), `"code":"InvalidParameter"`)
						assert.Contains(t, recorder.Body.String(), "frames is not supported")
					}
					assert.NotContains(t, recorder.Body.String(), "doubao-seedance")
					assert.NotContains(t, recorder.Body.String(), "jd-fixture-request")
				}
				assert.NotContains(t, recorder.Body.String(), "create_outcome_unknown")
				assert.Equal(t, model.TaskCreateAttemptRejected, attempt.Status)
				assert.Equal(t, model.TaskCreateAttemptBillingReleased, attempt.BillingHoldState)
				assert.Equal(t, 10000, finalUser.Quota)
				assert.Equal(t, 10000, finalToken.RemainQuota)
				assert.Zero(t, finalToken.UsedQuota)
				_, err := model.ReleaseTaskCreateAttemptHold(attempt.ID, model.TaskCreateAttemptRejected)
				require.NoError(t, err)
				require.NoError(t, db.First(&finalUser, user.Id).Error)
				require.NoError(t, db.First(&finalToken, token.Id).Error)
				assert.Equal(t, 10000, finalUser.Quota, "repeated release must not credit twice")
				assert.Equal(t, 10000, finalToken.RemainQuota)
				assert.Zero(t, finalToken.UsedQuota)
			} else {
				assert.Equal(t, http.StatusServiceUnavailable, recorder.Code, recorder.Body.String())
				assert.Contains(t, recorder.Body.String(), "create_outcome_unknown")
				assert.Equal(t, model.TaskCreateAttemptUnknown, attempt.Status)
				assert.Equal(t, model.TaskCreateAttemptBillingHeld, attempt.BillingHoldState)
				assert.Equal(t, 9300, finalUser.Quota)
				assert.Equal(t, 9300, finalToken.RemainQuota)
			}
		})
	}
}
