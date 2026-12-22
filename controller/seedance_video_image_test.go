package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/clienterrlog"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/plugins"
	kitdto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const jdImageInput = `{"model":"customer-video","duration":4,"seed":0,"generate_audio":false,"bitrate_mode":{"opaque":9007199254740993},"content":[{"type":"image_url","role":"first_frame","image_url":{"url":"https://1.1.1.1:8443/a%2fb?x=2&x=1"}},{"type":"image_url","role":"last_frame","image_url":{"url":"https://1.1.1.1:8443/a%2fb?x=2&x=1"}},{"type":"text","text":"test"}]}`

func jdImageChannel(t *testing.T, fx *seedanceFundsFixture, protocol dto.AssetUpstreamProtocol, handler http.HandlerFunc) *model.Channel {
	t.Helper()
	require.NoError(t, fx.db.AutoMigrate(&model.ChannelDefaultAssetGroup{}, &model.ChannelAssetScopeIdentity{}, &model.UpstreamAssetGroup{}, &model.SeedanceGroupDispatch{}, &model.SeedanceSaveReceipt{}, &model.Ability{}, &model.AuditLog{}))
	var ch model.Channel
	require.NoError(t, fx.db.First(&ch, fx.channelID).Error)
	upstream := httptest.NewServer(handler)
	t.Cleanup(upstream.Close)
	ch.BaseURL = &upstream.URL
	ch.SetOtherSettings(dto.ChannelOtherSettings{VideoUpstreamProtocol: dto.VideoUpstreamProtocolJDCloudModelArkV3, AssetUpstreamProtocol: protocol, AssetProvider: "route+1", AssetProviderProject: "studio", AssetMinURLTTLSeconds: 3600})
	require.NoError(t, fx.db.Save(&ch).Error)
	require.NoError(t, fx.db.Save(&model.ChannelAssetScopeIdentity{ChannelID: ch.Id, Identity: "fixture"}).Error)
	return &ch
}

func TestJDVideoImageBeforeHold(t *testing.T) {
	for _, mode := range []dto.AssetUpstreamProtocol{dto.AssetUpstreamProtocolNone, dto.AssetUpstreamProtocolJDCloud} {
		t.Run(string(mode), func(t *testing.T) {
			fx := seedanceDraftFixture(t, dto.VideoUpstreamProtocolJDCloudModelArkV3, "sdan-2.5-ry")
			if mode == dto.AssetUpstreamProtocolJDCloud {
				setupUpstreamAssetOwner(t, fx.db, fx.channelID, fx.userID)
			}
			var creates, queries, videos atomic.Int32
			ch := jdImageChannel(t, fx, mode, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/task/contents/generations/tasks" {
					var attempt model.TaskCreateAttempt
					assert.NoError(t, fx.db.Order("id desc").First(&attempt).Error)
					assert.Equal(t, model.TaskCreateAttemptSending, attempt.Status)
					assert.Equal(t, model.TaskCreateAttemptBillingHeld, attempt.BillingHoldState)
					assert.Equal(t, "client-test-trace", r.Header.Get("Trace-Id"))
					var wire map[string]common.RawMessage
					if !assert.NoError(t, common.DecodeJson(r.Body, &wire)) {
						return
					}
					n := videos.Add(1)
					assert.Equal(t, `"sdan-2.5-ry"`, string(wire["model"]))
					assert.Equal(t, "0", string(wire["seed"]))
					assert.Equal(t, "false", string(wire["generate_audio"]))
					assert.Equal(t, `{"opaque":9007199254740993}`, string(wire["bitrate_mode"]))
					assert.JSONEq(t, fmt.Sprintf(`[{"type":"image_url","role":"first_frame","image_url":{"url":"asset:// img-%[1]d "}},{"type":"image_url","role":"last_frame","image_url":{"url":"asset:// img-%[1]d "}},{"type":"text","text":"test"}]`, n), string(wire["content"]))
					fmt.Fprintf(w, `{"id":"cgt-%d"}`, n)
					return
				}
				assert.Equal(t, "route+1", r.URL.Query().Get("provider"))
				var body map[string]string
				if !assert.NoError(t, common.DecodeJson(r.Body, &body)) {
					return
				}
				assert.Equal(t, "studio", body["ProjectName"])
				if r.URL.Path == "/v1/asset/CreateAssetGroup" {
					// The admin operation holds the server DB session lock.
					// A remote group service does not need a gateway DB connection.
					assert.Equal(t, service.DefaultAssetGroupName, body["Name"])
					fmt.Fprint(w, `{"Result":{"Id":" group "}}`)
					return
				}
				var count int64
				assert.NoError(t, fx.db.Model(&model.TaskCreateAttempt{}).Count(&count).Error)
				assert.EqualValues(t, videos.Load(), count)
				switch r.URL.Path {
				case "/v1/asset/CreateAsset":
					assert.Equal(t, " group ", body["GroupId"])
					assert.Equal(t, "Image", body["AssetType"])
					assert.Regexp(t, `^video_[a-z0-9-]{1,58}$`, body["Name"])
					assert.Equal(t, "https://1.1.1.1:8443/a%2fb?x=2&x=1", body["URL"])
					fmt.Fprintf(w, `{"Result":{"Id":" img-%d "}}`, creates.Add(1))
				case "/v1/asset/GetAsset":
					n := queries.Add(1)
					assert.Equal(t, fmt.Sprintf(" img-%d ", n), body["Id"])
					fmt.Fprintf(w, `{"Result":{"Id":" img-%d ","GroupId":"other","Status":"Active"}}`, n)
				default:
					t.Error("unexpected operation")
				}
			})
			status, err := service.GetChannelDefaultAssetGroupStatus(ch)
			require.NoError(t, err)
			require.True(t, status.Supported)
			require.False(t, status.Configured)
			missing := jdVideoRequest(fx, http.MethodPost, jdVideoTasks, jdImageInput)
			require.Equal(t, 409, missing.Code, missing.Body.String())
			assert.Contains(t, missing.Body.String(), `"conflict"`)
			_, ok := seedanceSaveTestRequest(t, "PUT", "/api/channel/", map[string]any{"id": ch.Id, "seedance_plugin_version": plugins.SeedanceVersion()}, "prepare", "", UpdateChannel)
			require.True(t, ok)
			for n := 1; n <= 2; n++ {
				rec := jdVideoRequestWithKey(fx, http.MethodPost, jdVideoTasks, jdImageInput, "same-image-request")
				require.Equal(t, 200, rec.Code, rec.Body.String())
				assert.NotContains(t, rec.Body.String(), "img-")
				task := fx.loadTask(decodeSeedanceFundsCreateID(t, rec.Body.String()))
				private, err := common.Marshal(task.PrivateData)
				require.NoError(t, err)
				for _, s := range []string{"img-", "1.1.1.1", "video-image.invalid"} {
					assert.False(t, strings.Contains(string(private), s))
				}
				assert.EqualValues(t, n, creates.Load())
				assert.EqualValues(t, n, queries.Load())
				assert.EqualValues(t, n, videos.Load())
			}
		})
	}
}

func TestJDVideoImageFailsBeforeAttempt(t *testing.T) {
	require.NoError(t, i18n.Init())
	for _, tc := range []struct {
		name                  string
		status, creates, gets int
	}{
		{"redirect", 502, 1, 0},
		{"blank", 502, 1, 0},
		{"wrong_id", 502, 1, 1},
		{"contradiction", 502, 1, 1},
		{"limited", 429, 1, 1},
		{"rejected", 400, 1, 1},
		{"missing", 502, 1, 1},
		{"tenant", 503, 0, 0},
		{"wallet", 403, 0, 0},
		{"token", 403, 0, 0},
		{"spent_subscription", 403, 0, 0},
		{"padded", 400, 0, 0},
		{"private", 400, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := seedanceDraftFixture(t, dto.VideoUpstreamProtocolJDCloudModelArkV3, "sdan-2.5-ry")
			var creates, gets atomic.Int32
			ch := jdImageChannel(t, fx, dto.AssetUpstreamProtocolNone, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/asset/CreateAsset":
					creates.Add(1)
					switch tc.name {
					case "redirect":
						http.Redirect(w, r, "/forbidden", 307)
					case "blank":
						fmt.Fprint(w, `{"Result":{"Id":"  "}}`)
					default:
						fmt.Fprint(w, `{"Result":{"Id":"private-id"}}`)
					}
				case "/v1/asset/GetAsset":
					gets.Add(1)
					switch tc.name {
					case "limited":
						w.WriteHeader(429)
					case "missing":
						w.WriteHeader(404)
					case "wrong_id":
						fmt.Fprint(w, `{"Result":{"Id":"other","Status":"Active"}}`)
					case "rejected":
						fmt.Fprint(w, `{"Result":{"Id":"private-id","Status":"Failed"}}`)
					default:
						fmt.Fprint(w, `{"Result":{"Id":"private-id","Status":"Active","ErrorCode":"private-error"}}`)
					}
				default:
					t.Error("unexpected video submission, redirect or group creation")
				}
			})
			require.NoError(t, model.DB.Create(&model.ChannelDefaultAssetGroup{ChannelID: ch.Id, ProviderGroupID: "group"}).Error)
			input := jdImageInput
			switch tc.name {
			case "tenant":
				fx.onInterpose(func(*gin.Context) {
					settings := ch.GetOtherSettings()
					settings.AssetProvider = "replacement"
					ch.SetOtherSettings(settings)
					require.NoError(t, fx.db.Save(ch).Error)
					require.NoError(t, fx.db.Save(&model.ChannelDefaultAssetGroup{ChannelID: ch.Id, ProviderGroupID: "new-group"}).Error)
				})
			case "spent_subscription":
				var user model.User
				require.NoError(t, fx.db.First(&user, fx.userID).Error)
				user.SetSetting(kitdto.UserSetting{BillingPreference: "subscription_only"})
				require.NoError(t, fx.db.Save(&user).Error)
				require.NoError(t, fx.db.AutoMigrate(&model.SubscriptionPlan{}))
				plan := model.SubscriptionPlan{Id: 6543, QuotaResetPeriod: model.SubscriptionResetNever}
				require.NoError(t, fx.db.Create(&plan).Error)
				now := common.GetTimestamp()
				require.NoError(t, fx.db.Create(&model.UserSubscription{UserId: fx.userID, PlanId: plan.Id, Status: "active", StartTime: now - 1, EndTime: now + 3600, AmountTotal: 10000000, AmountUsed: 10000000}).Error)
			case "padded":
				input = strings.ReplaceAll(input, "https://", " https://")
			case "token":
				require.NoError(t, fx.db.Model(&model.Token{}).Where("user_id = ?", fx.userID).Update("remain_quota", 1).Error)
			case "wallet":
				require.NoError(t, fx.db.Model(&model.User{}).Where("id = ?", fx.userID).Update("quota", 1).Error)
			case "private":
				input = strings.ReplaceAll(input, "1.1.1.1", "127.0.0.1")
			}
			balance := fx.userQuota()
			rec := jdVideoRequest(fx, http.MethodPost, jdVideoTasks, input)
			assert.Equal(t, tc.status, rec.Code, rec.Body.String())
			assert.NotContains(t, rec.Body.String(), "private-")
			assert.EqualValues(t, tc.creates, creates.Load())
			assert.EqualValues(t, tc.gets, gets.Load())
			assert.Equal(t, balance, fx.userQuota())
			for _, table := range []any{&model.TaskCreateAttempt{}, &model.Task{}} {
				var count int64
				require.NoError(t, fx.db.Model(table).Count(&count).Error)
				assert.Zero(t, count)
			}
		})
	}
}

func TestJDVideoImageBalanceChangesDuringPreparation(t *testing.T) {
	fx := seedanceDraftFixture(t, dto.VideoUpstreamProtocolJDCloudModelArkV3, "sdan-2.5-ry")
	ch := jdImageChannel(t, fx, dto.AssetUpstreamProtocolNone, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/asset/CreateAsset":
			fmt.Fprint(w, `{"Result":{"Id":"private-id"}}`)
		case "/v1/asset/GetAsset":
			assert.NoError(t, fx.db.Model(&model.User{}).Where("id = ?", fx.userID).Update("quota", 1).Error)
			fmt.Fprint(w, `{"Result":{"Id":"private-id","Status":"Active"}}`)
		default:
			t.Error("unexpected video submission or asset compensation")
		}
	})
	require.NoError(t, model.DB.Create(&model.ChannelDefaultAssetGroup{ChannelID: ch.Id, ProviderGroupID: "group"}).Error)
	rec := jdVideoRequest(fx, http.MethodPost, jdVideoTasks, jdImageInput)
	require.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), "insufficient_quota")
	var attempt model.TaskCreateAttempt
	require.NoError(t, fx.db.First(&attempt).Error)
	assert.Equal(t, model.TaskCreateAttemptRejected, attempt.Status)
	assert.Equal(t, model.TaskCreateAttemptBillingReleased, attempt.BillingHoldState)
	assert.Equal(t, 1, fx.userQuota())
	var token model.Token
	require.NoError(t, fx.db.Where("user_id = ?", fx.userID).First(&token).Error)
	assert.Equal(t, seedanceFundsInitialQuota, token.RemainQuota)
	var count int64
	require.NoError(t, fx.db.Model(&model.Task{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestJDVideoImagePreservesBusinessError(t *testing.T) {
	require.NoError(t, i18n.Init())
	for _, tc := range []struct {
		name, op     string
		status, want int
		public       string
	}{
		{"failed_create", "create_asset", 201, 400, "MediaRejected"},
		{"failed_get", "get_asset", 200, 400, "MediaRejected"},
		{"failed_http", "get_asset", 422, 422, "MediaRejected"},
		{"metadata", "create_asset", 200, 400, "MediaRejected"},
		{"denied", "get_asset", 403, 403, "MediaRejected"},
		{"invalid", "create_asset", 422, 422, "MediaRejected"},
		{"limited", "create_asset", 429, 429, "rate_limit_exceeded"},
		{"credentials", "get_asset", 401, 502, "upstream_auth_error"},
		{"unavailable", "get_asset", 503, 502, "upstream_unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := seedanceDraftFixture(t, dto.VideoUpstreamProtocolJDCloudModelArkV3, "sdan-2.5-ry")
			ch := jdImageChannel(t, fx, dto.AssetUpstreamProtocolNone, func(w http.ResponseWriter, r *http.Request) {
				if tc.op == "get_asset" && r.URL.Path == "/v1/asset/CreateAsset" {
					fmt.Fprint(w, `{"Result":{"Id":"i-private"}}`)
					return
				}
				expected := "/v1/asset/CreateAsset"
				if tc.op == "get_asset" {
					expected = "/v1/asset/GetAsset"
				}
				assert.Equal(t, expected, r.URL.Path)
				w.WriteHeader(tc.status)
				if strings.HasPrefix(tc.name, "failed") {
					fmt.Fprint(w, `{"Result":{"Id":"i-private","Status":"Failed","ErrorCode":"MediaRejected","ErrorMessage":"Unsupported format i-private studio https://invalid.example/test"}}`)
				} else {
					fmt.Fprint(w, `{"ResponseMetadata":{"Error":{"Code":"MediaRejected","Message":"Unsupported format studio https://invalid.example/test"}}}`)
				}
			})
			require.NoError(t, fx.db.Create(&model.ChannelDefaultAssetGroup{ChannelID: ch.Id, ProviderGroupID: "test-default"}).Error)
			fx.onInterpose(func(c *gin.Context) {
				clienterrlog.Recorder()(c)
				report, ok := clienterrlog.PeekReport(c.Request.Context())
				require.True(t, ok)
				assert.Equal(t, "video_image_preparation", report.Stage)
				assert.Equal(t, tc.op, report.Detail["operation"])
				assert.Equal(t, tc.public, report.PublicCode)
				assert.Equal(t, string(dto.VideoUpstreamProtocolJDCloudModelArkV3), report.Protocol)
				if tc.status >= 400 {
					assert.Equal(t, "upstream_http", report.Reason)
				}
				assert.Equal(t, fmt.Sprint(tc.status), report.Detail["upstream_status"])
				assert.Equal(t, "MediaRejected", report.Detail["provider_code"])
				reason := report.Detail["provider_message"]
				assert.Contains(t, reason, "Unsupported format")
				for _, secret := range []string{"studio", "i-private", "invalid.example"} {
					assert.NotContains(t, reason, secret)
				}
			})
			rec := jdVideoRequest(fx, http.MethodPost, jdVideoTasks, jdImageInput)
			assert.Equal(t, tc.want, rec.Code)
			assert.Contains(t, rec.Body.String(), tc.public)
			if tc.public == "MediaRejected" {
				assert.Contains(t, rec.Body.String(), "Unsupported format")
			} else {
				assert.NotContains(t, rec.Body.String(), "Unsupported format")
			}
			for _, secret := range []string{"studio", "i-private", "invalid.example"} {
				assert.NotContains(t, rec.Body.String(), secret)
			}
			var count int64
			require.NoError(t, fx.db.Model(&model.TaskCreateAttempt{}).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestJDVideoImageOrderedDeduplication(t *testing.T) {
	fx := seedanceDraftFixture(t, dto.VideoUpstreamProtocolJDCloudModelArkV3, "sdan-2.5-ry")
	var creates, queries, videos atomic.Int32
	ch := jdImageChannel(t, fx, dto.AssetUpstreamProtocolNone, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/task/contents/generations/tasks" {
			videos.Add(1)
			var request dto.ModelArkVideoCreateRequest
			if !assert.NoError(t, common.DecodeJson(r.Body, &request)) || !assert.Len(t, request.Content, 4) {
				return
			}
			for i, id := range []string{"A", "B", "A", "A"} {
				assert.Equal(t, common.GetPointer("reference_image"), request.Content[i].Role)
				if assert.NotNil(t, request.Content[i].ImageURL) {
					assert.Equal(t, "asset://prepared-"+id, request.Content[i].ImageURL.URL)
				}
			}
			fmt.Fprint(w, `{"id":"cgt-ordered"}`)
			return
		}
		var body map[string]string
		if !assert.NoError(t, common.DecodeJson(r.Body, &body)) {
			return
		}
		switch r.URL.Path {
		case "/v1/asset/CreateAsset":
			creates.Add(1)
			fmt.Fprintf(w, `{"Result":{"Id":"prepared-%s"}}`, strings.TrimPrefix(body["URL"], "https://1.1.1.1/"))
		case "/v1/asset/GetAsset":
			queries.Add(1)
			fmt.Fprintf(w, `{"Result":{"Id":"%s","Status":"Active"}}`, body["Id"])
		default:
			t.Error("unexpected operation")
		}
	})
	require.NoError(t, fx.db.Create(&model.ChannelDefaultAssetGroup{ChannelID: ch.Id, ProviderGroupID: "test-default"}).Error)
	var items []string
	for _, id := range []string{"A", "B", "A", "A"} {
		items = append(items, fmt.Sprintf(`{"type":"image_url","role":"reference_image","image_url":{"url":"https://1.1.1.1/%s"}}`, id))
	}
	rec := jdVideoRequest(fx, http.MethodPost, jdVideoTasks, `{"model":"customer-video","duration":4,"content":[`+strings.Join(items, ",")+`]}`)
	require.Equal(t, 200, rec.Code, rec.Body.String())
	assert.EqualValues(t, 2, creates.Load())
	assert.EqualValues(t, 2, queries.Load())
	assert.EqualValues(t, 1, videos.Load())
}

func TestJDVideoImageSubmissionErrorRedactsTemporaryID(t *testing.T) {
	fx := seedanceDraftFixture(t, dto.VideoUpstreamProtocolJDCloudModelArkV3, "sdan-2.5-ry")
	ch := jdImageChannel(t, fx, dto.AssetUpstreamProtocolNone, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/asset/CreateAsset":
			fmt.Fprint(w, `{"Result":{"Id":"opaque-ephemeral"}}`)
		case "/v1/asset/GetAsset":
			fmt.Fprint(w, `{"Result":{"Id":"opaque-ephemeral","Status":"Active"}}`)
		case "/v1/task/contents/generations/tasks":
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"code":"InvalidParameter","message":"Invalid image size for opaque-ephemeral"}}`)
		default:
			t.Error("unexpected operation")
		}
	})
	require.NoError(t, fx.db.Create(&model.ChannelDefaultAssetGroup{ChannelID: ch.Id, ProviderGroupID: "test-default"}).Error)
	fx.onInterpose(func(c *gin.Context) {
		clienterrlog.Recorder()(c)
		report, ok := clienterrlog.PeekReport(c.Request.Context())
		require.True(t, ok)
		assert.Equal(t, "video_submission", report.Stage)
		assert.Equal(t, "upstream_http", report.Reason)
		assert.Equal(t, "InvalidParameter", report.PublicCode)
		assert.Equal(t, "400", report.Detail["upstream_status"])
		assert.Equal(t, "InvalidParameter", report.Detail["provider_code"])
		assert.Contains(t, report.Detail["provider_message"], "Invalid image size")
		assert.NotContains(t, report.Detail["provider_message"], "opaque-ephemeral")
	})
	rec := jdVideoRequest(fx, http.MethodPost, jdVideoTasks, jdImageInput)
	require.Equal(t, 400, rec.Code)
	assert.Contains(t, rec.Body.String(), "InvalidParameter")
	assert.Contains(t, rec.Body.String(), "Invalid image size")
	assert.NotContains(t, rec.Body.String(), "opaque-ephemeral")
	var attempt model.TaskCreateAttempt
	require.NoError(t, fx.db.First(&attempt).Error)
	for _, snapshot := range [][]byte{attempt.FrozenConnectionSnapshot, attempt.BillingSnapshot, attempt.RecoverySnapshot} {
		assert.False(t, strings.Contains(string(snapshot), "opaque-ephemeral"))
	}
}
