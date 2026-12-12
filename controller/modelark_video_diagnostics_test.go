package controller

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/clienterrlog"
	logtest "github.com/QuantumNous/new-api/clienterrlog/testutil"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Exercise the same authenticated exits as the error log UI, including
// validation before channel selection and the final public code projection.
func TestModelArkVideoRejectionsPersistDiagnostics(t *testing.T) {
	const vidu = "viduq3-drama-std"
	const jd = "sdan-2.0-tdapi"
	const text = `{"model":"customer-video","duration":4,"content":[{"type":"text","text":"fixture-private"}]}`
	for _, tc := range []struct {
		name, provider, input string
		status                int
		stage, reason, code   string
	}{
		{"invalid field", vidu, strings.Replace(text, `"duration"`, `"unexpected"`, 1), 400, "request_validation", "unsupported_parameter", "unsupported_parameter"},
		{"plugin parameter", vidu, strings.Replace(text, `"duration":4`, `"duration":4,"ratio":"bad"`, 1), 400, "request_validation", "invalid_video_parameter", "invalid_video_parameter"},
		{"opaque", vidu, `{"model":"customer-video","duration":4,"content":[{"type":"image_url","role":"first_frame","image_url":{"url":"asset://fixture-private"}}]}`, 400, "media_validation", "unsupported_asset_reference", "invalid_video_parameter"},
		{"last only", vidu, `{"model":"customer-video","duration":4,"content":[{"type":"image_url","role":"last_frame","image_url":{"url":"https://1.1.1.1/fixture-private"}}]}`, 400, "media_validation", "missing_first_frame", "invalid_video_parameter"},
		{"padding", jd, strings.ReplaceAll(jdImageInput, "https://", " https://"), 400, "source_validation", "invalid_source_url", "invalid_video_parameter"},
		{"blocked target", jd, strings.ReplaceAll(jdImageInput, "1.1.1.1", "127.0.0.1"), 400, "source_validation", "unsafe_network_target", "invalid_video_parameter"},
		{"dns config", jd, strings.ReplaceAll(jdImageInput, "1.1.1.1", "fixture.invalid"), 400, "source_validation", "dns_configuration_invalid", "invalid_video_parameter"},
		{"token", jd, jdImageInput, 403, "funding_preflight", clienterrlog.APIKeyQuotaInsufficient, "insufficient_quota"},
		{"wallet", jd, jdImageInput, 403, "funding_preflight", clienterrlog.WalletQuotaInsufficient, "insufficient_quota"},
		{"subscription", jd, jdImageInput, 403, "funding_preflight", clienterrlog.SubscriptionQuotaInsufficient, "insufficient_quota"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			protocol := dto.VideoUpstreamProtocolViduModelArkV3
			if tc.provider == jd {
				protocol = dto.VideoUpstreamProtocolJDCloudModelArkV3
			}
			fx := seedanceDraftFixture(t, protocol, tc.provider)
			if tc.provider == jd {
				ch := jdImageChannel(t, fx, dto.AssetUpstreamProtocolNone, func(w http.ResponseWriter, r *http.Request) {
					t.Error("preflight sent an upstream request")
					w.WriteHeader(500)
				})
				require.NoError(t, fx.db.Create(&model.ChannelDefaultAssetGroup{ChannelID: ch.Id, ProviderGroupID: "fixture-private"}).Error)
			}
			switch tc.name {
			case "dns config":
				t.Setenv("PROTECTED_FETCH_DNS_SERVER", "invalid")
			case "token":
				require.NoError(t, fx.db.Model(&model.Token{}).Where("user_id = ?", fx.userID).Update("remain_quota", 1).Error)
			case "wallet":
				require.NoError(t, fx.db.Model(&model.User{}).Where("id = ?", fx.userID).Update("quota", 1).Error)
			case "subscription":
				var user model.User
				require.NoError(t, fx.db.First(&user, fx.userID).Error)
				settings := user.GetSetting()
				settings.BillingPreference = "subscription_only"
				user.SetSetting(settings)
				require.NoError(t, fx.db.Save(&user).Error)
			}
			capture := logtest.New(t)
			fx.engine = gin.New()
			fx.engine.POST(jdVideoTasks, capture.Middleware(), middleware.RouteTag("relay"), middleware.TokenAuth(),
				middleware.TaskClientProtocol(model.TaskClientProtocolModelArkV3), middleware.TaskCreateResponseContract(),
				middleware.ModelArkVideoCreateConvert(), middleware.ResolveSeedanceChannel(), RelayTask)
			before := fx.userQuota()
			rec := jdVideoRequest(fx, http.MethodPost, jdVideoTasks, tc.input)
			require.Eventually(t, func() bool {
				h := capture.Health()
				return h.Accepted == h.Persisted+h.PersistFailed
			}, time.Second, time.Millisecond)
			require.Equal(t, tc.status, rec.Code)
			var body struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &body))
			assert.Equal(t, tc.code, body.Error.Code)
			var events []model.ErrorEvent
			require.NoError(t, fx.db.Find(&events).Error)
			require.Len(t, events, 1)
			event := events[0]
			assert.Equal(t, tc.status, event.Status)
			assert.Equal(t, tc.stage, event.Stage)
			assert.Equal(t, tc.reason, event.Reason)
			assert.Equal(t, tc.code, event.PublicCode)
			assert.Equal(t, fx.userID, event.UserId)
			assert.Equal(t, before, fx.userQuota())
			assert.Zero(t, fx.createCalls.Load())
			var attempts int64
			require.NoError(t, fx.db.Model(&model.TaskCreateAttempt{}).Count(&attempts).Error)
			assert.Zero(t, attempts)
			for _, private := range []string{"fixture-private", "1.1.1.1", "fixture.invalid", "127.0.0.1", "unclassified"} {
				assert.NotContains(t, capture.String(), private)
				assert.NotContains(t, string(event.Detail), private)
			}
		})
	}
}
