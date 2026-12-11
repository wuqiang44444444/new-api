package service

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/MoeForge/moego/base64"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const seed21Tariff = `service_tier == "fast" ?
  tier("fast", p * 1.60 + c * 5.40 + cr * 0.32 + ai * 24.00 + ai_cr * 4.80) :
  service_tier == "flex" ?
  tier("flex", p * 0.40 + c * 1.35 + cr * 0.16 + ai * 6.00 + ai_cr * 2.40) :
  tier("default", p * 0.80 + c * 2.70 + cr * 0.16 + ai * 12.00 + ai_cr * 2.40)`

func arkAudioTestInfo() *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeVolcEngine, UpstreamModelName: ArkPrefixCacheModelVersion},
		RelayFormat: types.RelayFormatOpenAI,
		RelayMode:   relayconstant.RelayModeChatCompletions,
		TieredBillingSnapshot: &billingexpr.BillingSnapshot{
			BillingMode: "tiered_expr", ExprString: seed21Tariff, ExprHash: billingexpr.ExprHashString(seed21Tariff),
			QuotaPerUnit: 1_000_000, PreConsumeMultiplier: 1, GroupRatio: 1,
		},
		FinalPreConsumedQuota: 24000,
		// The client requested fast. A real default receipt must win.
		BillingRequestInput: &billingexpr.RequestInput{ServiceTier: "fast"},
	}
}

func TestArkAudioBillingTerminalReceipt(t *testing.T) {
	for _, tc := range []struct {
		name, tier        string
		responses, stream bool
		want              float64
	}{
		{"chat", "default", false, false, 5856.28},
		{"responses", "default", true, false, 5856.28},
		{"chat SSE", "default", false, true, 5856.28},
		{"responses SSE", "default", true, true, 5856.28},
		{"actual fast", "fast", false, true, 11712.56},
		{"actual flex", "flex", true, true, 4455.18},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := arkAudioTestInfo()
			info.ArkAudioBilling = &relaycommon.ArkAudioBillingEvidence{MayContainAudio: true}
			usage := `"prompt_tokens":1584,"completion_tokens":2,"prompt_tokens_details":{"cached_tokens":1336,"audio_tokens":1500,"audio_cached_tokens":1268}`
			if tc.responses {
				usage = `"input_tokens":1584,"output_tokens":2,"input_tokens_details":{"cached_tokens":1336,"audio_tokens":1500,"audio_cached_tokens":1268}`
			}
			choices := "[]"
			if !tc.stream {
				choices = "[{}]"
			}
			wire := fmt.Sprintf(`{"id":"test","model":%q,"status":"completed","service_tier":%q,"choices":%s,"usage":{%s}}`, ArkPrefixCacheModelVersion, tc.tier, choices, usage)
			if tc.responses && tc.stream {
				wire = `{"type":"response.completed","response":` + wire + `}`
			}
			ObserveArkAudioBillingReceipt(info, []byte(wire), tc.responses, tc.stream)
			ObserveArkAudioBillingReceipt(info, []byte(`{"usage":{}}`), tc.responses, tc.stream)
			ok, quota, result := TryTieredSettle(info, billingexpr.TokenParams{P: 9000})
			require.True(t, ok)
			require.NotNil(t, result)
			assert.InDelta(t, tc.want, result.ActualQuotaBeforeGroup, 1e-6)
			assert.Equal(t, tc.tier, result.ServiceTier)
			assert.Equal(t, common.QuotaRound(tc.want), quota)
			require.NotNil(t, result.BillingTokens)
			assert.Equal(t, billingexpr.TokenParams{P: 16, CR: 68, AI: 232, AICR: 1268, C: 2, Len: 1584}, *result.BillingTokens)
			other := model.NewLogOther()
			InjectTieredBillingInfo(other, info, result)
			var logged struct {
				Status string             `json:"billing_usage_status"`
				Tier   string             `json:"service_tier"`
				Tokens map[string]float64 `json:"billing_tokens"`
			}
			require.NoError(t, common.UnmarshalJsonStr(other.JSONString(), &logged))
			assert.Equal(t, "confirmed", logged.Status)
			assert.Equal(t, tc.tier, logged.Tier)
			assert.Equal(t, float64(1268), logged.Tokens["ai_cr"])
		})
	}
}

func TestArkAudioBillingUnverifiedUsageReturnsModelHold(t *testing.T) {
	for _, details := range []string{
		`{"cached_tokens":1336,"audio_tokens":1500}`,
		`{"cached_tokens":1336,"audio_tokens":1500,"audio_cached_tokens":-1}`,
		`{"cached_tokens":1336}`,
		`{"cached_tokens":1336,"audio_tokens":1500,"audio_cached_tokens":1337}`,
	} {
		info := arkAudioTestInfo()
		info.ArkAudioBilling = &relaycommon.ArkAudioBillingEvidence{MayContainAudio: true}
		wire := fmt.Sprintf(`{"id":"test","model":%q,"service_tier":"default","choices":[{}],"usage":{"prompt_tokens":1584,"completion_tokens":2,"prompt_tokens_details":%s}}`, ArkPrefixCacheModelVersion, details)
		ObserveArkAudioBillingReceipt(info, []byte(wire), false, false)
		ok, charge, result := TryTieredSettle(info, billingexpr.TokenParams{P: 1584, AI: 1500})
		require.True(t, ok)
		assert.Zero(t, charge)
		assert.Nil(t, result)
		other := model.NewLogOther()
		InjectTieredBillingInfo(other, info, result)
		assert.Contains(t, other.JSONString(), `"billing_usage_status":"unverified"`)
		assert.NotContains(t, other.JSONString(), "billing_tokens")
	}
}

func TestArkAudioBillingReservesAudioBeforeSending(t *testing.T) {
	var pcm bytes.Buffer
	pcm.WriteString("RIFF")
	require.NoError(t, binary.Write(&pcm, binary.LittleEndian, uint32(16036)))
	pcm.WriteString("WAVEfmt ")
	for _, field := range []any{uint32(16), uint16(1), uint16(1), uint32(8000), uint32(16000), uint16(2), uint16(16)} {
		require.NoError(t, binary.Write(&pcm, binary.LittleEndian, field))
	}
	pcm.WriteString("data")
	require.NoError(t, binary.Write(&pcm, binary.LittleEndian, uint32(16000)))
	pcm.Write(make([]byte, 16000))

	info := arkAudioTestInfo()
	billing := &recordingBillingSettler{}
	info.Billing = billing
	context, _ := gin.CreateTestContext(httptest.NewRecorder())
	context.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	raw := fmt.Sprintf(`{"model":%q,"stream":true,"messages":[{"role":"user","content":[{"type":"input_audio","input_audio":{"format":"wav","data":%q}}]}]}`, ArkPrefixCacheModelVersion, base64.StdEncoding.EncodeToString(pcm.Bytes()))
	reader, apiErr := PrepareArkAudioBillingRequest(context, info, bytes.NewBufferString(raw))
	require.Nil(t, apiErr)
	require.NotNil(t, reader)
	require.True(t, info.ArkAudioBilling.MayContainAudio)
	require.GreaterOrEqual(t, billing.GetPreConsumedQuota(), 7*24)
}

func TestArkAudioTariffDisplaysAllTiersAndKeepsTextSessionBudget(t *testing.T) {
	info := arkAudioTestInfo()
	projection, err := billingexpr.DisplayProjectionForWithRate(seed21Tariff, nil)
	require.NoError(t, err)
	require.Equal(t, billingexpr.DisplayStatusExact, projection.Status)
	require.Len(t, projection.Tiers, 3)
	assert.Equal(t, 4.8, projection.Tiers[0].UnitPrices["ai_cr"])
	assert.Equal(t, 2.4, projection.Tiers[1].UnitPrices["ai_cr"])
	assert.Equal(t, 2.4, projection.Tiers[2].UnitPrices["ai_cr"])
	quota, err := ArkSessionInferenceHold(info, 100, 20)
	require.NoError(t, err)
	assert.Equal(t, 268, quota)
}

func TestArkAudioBillingBooksWalletAndKeyDeltas(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		hold, booked, keyCharge int
		confirm, keyFailure     bool
	}{
		{"verified refund", 7000, 5856, 5856, true, false},
		{"verified additional charge", 2000, 5856, 5856, true, false},
		{"unverified full refund", 7000, 0, 0, false, false},
		{"key adjustment failure", 7000, 0, 7000, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			truncate(t)
			const id, balance = 992, 50000
			const key = "ark-audio-test-key"
			seedUser(t, id, balance)
			seedChannel(t, id)
			seedToken(t, id, id, key, balance)
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
			info := arkAudioTestInfo()
			info.UserId, info.TokenId, info.ChannelId = id, id, id
			info.OriginModelName, info.UsingGroup, info.TokenKey = ArkPrefixCacheModelVersion, "default", key
			info.UserSetting = dto.UserSetting{BillingPreference: "wallet_only"}
			info.ForcePreConsume = true
			info.StartTime = time.Now()
			require.Nil(t, PreConsumeBilling(ctx, tc.hold, info))
			info.ArkAudioBilling = &relaycommon.ArkAudioBillingEvidence{MayContainAudio: true}
			if tc.confirm {
				wire := fmt.Sprintf(`{"id":"test","model":%q,"service_tier":"default","choices":[{}],"usage":{"prompt_tokens":1584,"completion_tokens":2,"prompt_tokens_details":{"cached_tokens":1336,"audio_tokens":1500,"audio_cached_tokens":1268}}}`, ArkPrefixCacheModelVersion)
				ObserveArkAudioBillingReceipt(info, []byte(wire), false, false)
			}
			if tc.keyFailure {
				require.NoError(t, model.DB.Exec("CREATE TRIGGER reject_ark_key_adjustment BEFORE UPDATE OF remain_quota ON tokens BEGIN SELECT RAISE(ABORT, 'test settlement failure'); END").Error)
				t.Cleanup(func() { require.NoError(t, model.DB.Exec("DROP TRIGGER reject_ark_key_adjustment").Error) })
			}
			PostTextConsumeQuota(ctx, info, &dto.Usage{PromptTokens: 1584, CompletionTokens: 2, TotalTokens: 1586}, nil)
			require.NoError(t, info.Billing.Settle(tc.booked))
			wallet, err := model.GetUserQuota(id, true)
			require.NoError(t, err)
			token, err := model.GetTokenById(id)
			require.NoError(t, err)
			assert.Equal(t, balance-tc.booked, wallet)
			assert.Equal(t, balance-tc.keyCharge, token.RemainQuota)
			log := getLastLog(t)
			require.NotNil(t, log)
			assert.Equal(t, tc.booked, log.Quota)
			if tc.keyFailure {
				assert.Contains(t, log.Other, `"billing_key_adjustment_pending_quota":-7000`)
			}
			if !tc.confirm {
				assert.NotContains(t, log.Other, `"billing_tokens"`)
			}
		})
	}
}

func TestArkAudioDefaultTariffRejectsUnpricedTier(t *testing.T) {
	const expression = `tier("default", p * 0.8 + ai_cr * 2.4)`
	info := arkAudioTestInfo()
	info.TieredBillingSnapshot.ExprString = expression
	info.TieredBillingSnapshot.ExprHash = billingexpr.ExprHashString(expression)
	info.ArkAudioBilling = &relaycommon.ArkAudioBillingEvidence{
		Receipt: &relaycommon.ArkAudioBillingReceipt{ServiceTier: "fast", Tokens: billingexpr.TokenParams{P: 5, AICR: 10}},
	}
	used, quota, result := TryTieredSettle(info, billingexpr.TokenParams{})
	require.True(t, used)
	assert.Zero(t, quota)
	assert.Nil(t, result)
	assert.Equal(t, "service_tier_not_priced", info.ArkAudioBilling.Reason)
}
