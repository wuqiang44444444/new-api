package controller

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestClaudeResponseUsageFiltersPreserveSettlement(t *testing.T) {
	const modelName = "claude-sonnet-4-6"
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			fixture := newNativeRelayErrorFixture(t)
			oldModelRatio := ratio_setting.ModelRatio2JSONString()
			require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"claude-sonnet-4-6":1}`))
			t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(oldModelRatio)) })
			general := operation_setting.GetGeneralSetting()
			oldPing, oldTimeout := general.PingIntervalEnabled, constant.StreamingTimeout
			oldCache, oldLog := common.MemoryCacheEnabled, common.LogConsumeEnabled
			general.PingIntervalEnabled, constant.StreamingTimeout = false, 10
			common.MemoryCacheEnabled, common.LogConsumeEnabled = false, true
			t.Cleanup(func() {
				general.PingIntervalEnabled, constant.StreamingTimeout = oldPing, oldTimeout
				common.MemoryCacheEnabled, common.LogConsumeEnabled = oldCache, oldLog
			})

			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if !stream {
					w.Header().Set("Content-Type", "application/json")
					w.Header().Set("ETag", `"original"`)
					_, _ = io.WriteString(w, `{"id":"msg_fixture","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[{"type":"text","text":"test answer"}],"stop_reason":"end_turn","usage":{"input_tokens":20,"output_tokens":4,"cache_read_input_tokens":8,"cache_creation_input_tokens":2,"cost":0.01,"cost_nano_usd":10000000,"cost_extra":7,"Cost":8}}`)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				for _, frame := range []string{
					`{"type":"message_start","message":{"id":"msg_fixture","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[],"usage":{"input_tokens":20,"output_tokens":0,"cache_read_input_tokens":8,"cache_creation_input_tokens":2,"cost":0.005,"cost_nano_usd":5000000,"cost_extra":7,"Cost":8}}}`,
					`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
					`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"test answer"}}`,
					`{"type":"content_block_stop","index":0}`,
					`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":20,"output_tokens":4,"cache_read_input_tokens":8,"cache_creation_input_tokens":2,"cost":0.01,"cost_nano_usd":10000000,"cost_extra":7,"Cost":8}}`,
					`{"type":"message_stop"}`,
				} {
					_, _ = fmt.Fprintf(w, "data: %s\n\n", frame)
				}
			}))
			t.Cleanup(upstream.Close)
			channel := model.Channel{
				Name: "usage filtering fixture", Type: constant.ChannelTypeAnthropic, Key: "fixture", BaseURL: &upstream.URL,
				Status: common.ChannelStatusEnabled, Group: "default", Models: modelName,
			}
			require.NoError(t, fixture.db.Create(&channel).Error)

			var baselineQuota int
			cumulativeQuota := 0
			for _, test := range []struct {
				name        string
				rules       []string
				hidesTokens bool
			}{
				{name: "baseline"},
				{name: "costs-only", rules: []string{"usage.cost", "usage.cost_nano_usd"}},
				{name: "explicit-tokens", rules: []string{"usage.cost", "usage.cost_nano_usd", "usage.input_tokens", "usage.cache_read_input_tokens"}, hidesTokens: true},
			} {
				channel.SetSetting(dto.ChannelSettings{ResponseUsageFilters: test.rules})
				require.NoError(t, fixture.db.Model(&channel).Update("setting", channel.Setting).Error)
				selected, err := model.GetChannelById(channel.Id, true)
				require.NoError(t, err)
				engine := gin.New()
				engine.POST("/v1/messages", func(c *gin.Context) {
					c.Set(common.RequestIdKey, test.name)
					common.SetContextKey(c, constant.ContextKeyUserId, fixture.user.Id)
					common.SetContextKey(c, constant.ContextKeyUserQuota, fixture.user.Quota)
					common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
					common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
					common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only"})
					common.SetContextKey(c, constant.ContextKeyTokenId, fixture.token.Id)
					common.SetContextKey(c, constant.ContextKeyTokenKey, fixture.token.Key)
					require.Nil(t, middleware.SetupContextForSelectedChannel(c, selected, modelName))
					Relay(c, types.RelayFormatClaude)
				})
				request := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(fmt.Sprintf(
					`{"model":"%s","max_tokens":16,"stream":%t,"messages":[{"role":"user","content":"Hi"}]}`, modelName, stream)))
				request.Header.Set("Content-Type", "application/json")
				recorder := httptest.NewRecorder()
				engine.ServeHTTP(recorder, request)
				require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
				assert.Contains(t, recorder.Body.String(), "test answer")

				usages := []gjson.Result{gjson.Get(recorder.Body.String(), "usage")}
				if stream {
					assert.Contains(t, recorder.Body.String(), "event: message_stop")
					usages = nil
					for line := range strings.SplitSeq(recorder.Body.String(), "\n") {
						data, ok := strings.CutPrefix(line, "data: ")
						if !ok {
							continue
						}
						switch gjson.Get(data, "type").String() {
						case "message_start":
							usages = append(usages, gjson.Get(data, "message.usage"))
						case "message_delta":
							usages = append(usages, gjson.Get(data, "usage"))
						}
					}
					require.Len(t, usages, 2)
				}
				for _, usage := range usages {
					require.True(t, usage.IsObject())
					assert.Equal(t, len(test.rules) == 0, usage.Get("cost").Exists())
					assert.Equal(t, len(test.rules) == 0, usage.Get("cost_nano_usd").Exists())
					assert.Equal(t, int64(7), usage.Get("cost_extra").Int())
					assert.Equal(t, int64(8), usage.Get("Cost").Int())
					assert.Equal(t, !test.hidesTokens, usage.Get("input_tokens").Exists())
					assert.Equal(t, !test.hidesTokens, usage.Get("cache_read_input_tokens").Exists())
					assert.Equal(t, int64(2), usage.Get("cache_creation_input_tokens").Int())
				}
				assert.Equal(t, int64(4), usages[len(usages)-1].Get("output_tokens").Int())
				if !stream && len(test.rules) > 0 {
					assert.Empty(t, recorder.Header().Get("ETag"))
					assert.Equal(t, fmt.Sprint(recorder.Body.Len()), recorder.Header().Get("Content-Length"))
				}

				var consume model.Log
				require.NoError(t, fixture.db.Where("request_id = ? AND type = ?", test.name, model.LogTypeConsume).First(&consume).Error)
				if len(test.rules) == 0 {
					require.Positive(t, consume.Quota)
					baselineQuota = consume.Quota
				}
				assert.Equal(t, baselineQuota, consume.Quota)
				assert.Equal(t, 20, consume.PromptTokens)
				assert.Equal(t, 4, consume.CompletionTokens)
				assert.Equal(t, int64(8), gjson.Get(consume.Other, "cache_tokens").Int())
				assert.Equal(t, int64(2), gjson.Get(consume.Other, "cache_creation_tokens").Int())
				cumulativeQuota += consume.Quota
				var user model.User
				var token model.Token
				require.NoError(t, fixture.db.First(&user, fixture.user.Id).Error)
				require.NoError(t, fixture.db.First(&token, fixture.token.Id).Error)
				assert.Equal(t, fixture.user.Quota-cumulativeQuota, user.Quota)
				assert.Equal(t, fixture.token.RemainQuota-cumulativeQuota, token.RemainQuota)
			}
		})
	}
}
