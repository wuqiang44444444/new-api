package service

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	kitdto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupTPMTest(t *testing.T) *miniredis.Miniredis {
	t.Helper()
	require.NoError(t, i18n.Init())
	server := miniredis.RunT(t)
	server.SetTime(time.Unix(1797996959, 0))
	previous, enabled, count := common.RDB, common.RedisEnabled, constant.CountToken
	common.RDB = redis.NewClient(&redis.Options{Addr: server.Addr()})
	common.RedisEnabled, constant.CountToken = true, true
	t.Cleanup(func() {
		require.NoError(t, common.RDB.Close())
		common.RDB, common.RedisEnabled, constant.CountToken = previous, enabled, count
	})
	return server
}

type lostTPMReply struct {
	net.Conn
	drop *atomic.Bool
}

func (conn *lostTPMReply) Read(p []byte) (int, error) {
	n, err := conn.Conn.Read(p)
	if n > 0 && conn.drop.Swap(false) {
		return 0, io.EOF
	}
	return n, err
}

func TestChannelTPMNoReplayOnLostReply(t *testing.T) {
	server := setupTPMTest(t)
	var drop atomic.Bool
	previous := common.RDB
	common.RDB = redis.NewClient(&redis.Options{Addr: server.Addr(), Dialer: func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return &lostTPMReply{Conn: conn, drop: &drop}, nil
	}})
	t.Cleanup(func() {
		assert.NoError(t, common.RDB.Close())
		common.RDB = previous
	})
	ch := &model.Channel{Id: 99, TPMLimit: common.GetPointer(int64(100))}
	drop.Store(true)
	entry, _, err := admitInputTokens(t.Context(), ch, 40)
	require.Error(t, err)
	assert.Nil(t, entry)
	// The first 40 were committed although the client did not see the reply.
	held, _, err := admitInputTokens(t.Context(), ch, 30)
	require.NoError(t, err)
	require.NotNil(t, held)
	drop.Store(true)
	held.release(t.Context())
	full, _, err := admitInputTokens(t.Context(), ch, 60)
	require.NoError(t, err)
	require.NotNil(t, full)
	extra, _, err := admitInputTokens(t.Context(), ch, 1)
	require.NoError(t, err)
	assert.Nil(t, extra, "replaying a release would remove somebody else's capacity")
}

func TestChannelTPMConcurrentWindow(t *testing.T) {
	server := setupTPMTest(t)
	retries := common.RDB.Options().MaxRetries
	ch := &model.Channel{Id: 1, TPMLimit: common.GetPointer(int64(5000000))}
	type result struct {
		entry *channelTPMAdmission
		err   error
	}
	results := make(chan result, 20)
	start := make(chan struct{})
	ctx := t.Context()
	for range 20 {
		go func() {
			<-start
			entry, _, err := admitInputTokens(ctx, ch, 500000)
			results <- result{entry, err}
		}()
	}
	close(start)
	var held []*channelTPMAdmission
	for range 20 {
		r := <-results
		require.NoError(t, r.err)
		if r.entry != nil {
			held = append(held, r.entry)
		}
	}
	require.Len(t, held, 10)
	assert.Equal(t, retries, common.RDB.Options().MaxRetries)
	server.SetTime(time.Unix(1797996960, 0))
	*ch.TPMLimit = 3000000
	entry, _, err := admitInputTokens(ctx, ch, 1)
	require.NoError(t, err)
	assert.Nil(t, entry)
	*ch.TPMLimit = 5500000
	entry, _, err = admitInputTokens(ctx, ch, 500000)
	require.NoError(t, err)
	require.NotNil(t, entry)
	server.SetTime(time.Unix(1797997019, 0))
	entry, _, err = admitInputTokens(ctx, ch, 1)
	require.NoError(t, err)
	assert.Nil(t, entry)
	server.SetTime(time.Unix(1797997020, 0))
	entry, _, err = admitInputTokens(ctx, ch, 5000000)
	require.NoError(t, err)
	require.NotNil(t, entry)
	held[0].release(ctx)
	entry, _, err = admitInputTokens(ctx, ch, 1)
	require.NoError(t, err)
	assert.Nil(t, entry, "late release must not subtract a later bucket")
}

func tpmTextRequest(tokens int) (*gin.Context, *relaycommon.RelayInfo) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{OriginModelName: "test-model", TokenGroup: "default", UsingGroup: "default", RelayFormat: types.RelayFormatOpenAI, Request: &kitdto.GeneralOpenAIRequest{Prompt: "hello"}}
	info.SetEstimatePromptTokens(tokens)
	return c, info
}

func TestChannelTPMRetryAfterEarliestFit(t *testing.T) {
	server := setupTPMTest(t)
	db := setupChannelSelectAutoGroupsTest(t)
	createChannelSelectAutoGroupsChannel(t, db, 2, "default", "test-model")
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 2).Update("tpm_limit", 100).Error)
	model.InitChannelCache()
	first := &model.Channel{Id: 1, TPMLimit: common.GetPointer(int64(100))}
	second, err := model.CacheGetChannel(2)
	require.NoError(t, err)
	start := time.Unix(1797996959, 0)
	for _, step := range []struct {
		at     time.Duration
		ch     *model.Channel
		tokens int64
	}{{0, second, 20}, {10 * time.Second, second, 80}, {20 * time.Second, first, 100}} {
		server.SetTime(start.Add(step.at))
		entry, _, err := admitInputTokens(t.Context(), step.ch, step.tokens)
		require.NoError(t, err)
		require.NotNil(t, entry)
	}
	for _, scenario := range []struct {
		input int
		delay string
	}{{20, "41"}, {50, "51"}} {
		c, info := tpmTextRequest(scenario.input)
		require.True(t, DeferChannelTPMSetup(c, first, info.OriginModelName, func(*model.Channel) *types.NewAPIError {
			t.Fatal("both channels are full")
			return nil
		}))
		failure := PrepareChannelTPM(c, info)
		require.NotNil(t, failure)
		assert.Equal(t, http.StatusTooManyRequests, failure.StatusCode)
		assert.Equal(t, scenario.delay, c.Writer.Header().Get("Retry-After"))
	}
	server.SetTime(start.Add(70 * time.Second))
	entry, delay, err := admitInputTokens(t.Context(), second, 50)
	require.NoError(t, err)
	assert.Nil(t, entry)
	assert.EqualValues(t, 1, delay)
	server.SetTime(start.Add(71 * time.Second))
	entry, _, err = admitInputTokens(t.Context(), second, 50)
	require.NoError(t, err)
	assert.NotNil(t, entry)
}

func TestChannelTPMTransportRelease(t *testing.T) {
	setupTPMTest(t)
	var received atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received.Add(1)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
	}))
	defer server.Close()
	ch := &model.Channel{Id: 1, TPMLimit: common.GetPointer(int64(100))}
	for _, step := range []string{"canceled before send", "dial failed", "upstream closed without response"} {
		t.Run(step, func(t *testing.T) {
			c, info := tpmTextRequest(100)
			require.True(t, DeferChannelTPMSetup(c, ch, info.OriginModelName, func(*model.Channel) *types.NewAPIError { return nil }))
			require.Nil(t, PrepareChannelTPM(c, info))
			transport := &http.Transport{}
			defer transport.CloseIdleConnections()
			if step == "dial failed" {
				transport.DialContext = func(context.Context, string, string) (net.Conn, error) { return nil, io.ErrClosedPipe }
			}
			client := ChannelTPMClient(c, &http.Client{Transport: WithAPIRequestEvidenceTransport(transport)})
			req, err := http.NewRequest(http.MethodPost, server.URL, strings.NewReader("input"))
			require.NoError(t, err)
			if step == "canceled before send" {
				ctx, cancel := context.WithCancel(c.Request.Context())
				cancel()
				c.Request = c.Request.WithContext(ctx)
			}
			_, err = DoSynchronousTextRequest(client, req, c.Request.Context())
			require.Error(t, err)
			ReleaseUnstartedChannelTPM(c)
			entry, _, err := admitInputTokens(t.Context(), ch, 100)
			require.NoError(t, err)
			if step == "upstream closed without response" {
				assert.EqualValues(t, 1, received.Load())
				assert.Nil(t, entry)
				return
			}
			assert.Zero(t, received.Load())
			require.NotNil(t, entry)
			entry.release(t.Context())
		})
	}
}

func TestChannelTPMWebSocketHandshake(t *testing.T) {
	setupTPMTest(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()
	ch := &model.Channel{Id: 1, TPMLimit: common.GetPointer(int64(100))}
	for _, dialFails := range []bool{true, false} {
		c, info := tpmTextRequest(100)
		require.True(t, DeferChannelTPMSetup(c, ch, info.OriginModelName, func(*model.Channel) *types.NewAPIError { return nil }))
		require.Nil(t, PrepareChannelTPM(c, info))
		dialer := websocket.Dialer{}
		if dialFails {
			dialer.NetDialContext = func(context.Context, string, string) (net.Conn, error) { return nil, io.ErrClosedPipe }
		}
		_, resp, err := dialer.DialContext(ChannelTPMWebSocketContext(c), "ws"+strings.TrimPrefix(server.URL, "http"), nil)
		require.Error(t, err)
		if dialFails {
			require.Nil(t, resp)
		} else {
			require.NotNil(t, resp)
			_ = resp.Body.Close()
			assert.Equal(t, http.StatusForbidden, resp.StatusCode)
		}
		ReleaseUnstartedChannelTPM(c)
	}
	entry, _, err := admitInputTokens(t.Context(), ch, 1)
	require.NoError(t, err)
	assert.Nil(t, entry, "a rejected handshake may already have carried input")
}

func TestChannelTPMContractFirstGroupAndRetry(t *testing.T) {
	for _, cache := range []bool{false, true} {
		t.Run(map[bool]string{true: "memory", false: "database"}[cache], func(t *testing.T) {
			setupTPMTest(t)
			db := setupChannelSelectAutoGroupsTest(t)
			common.MemoryCacheEnabled = cache
			c, info := tpmTextRequest(500000)
			snapshot := &model.ContractEntitySnapshot{Id: 1, UserId: 1, Version: 1, Enabled: true}
			for i, group := range []string{"default", "default", "vip", "vip", "default"} {
				id := i + 1
				priority := []int{100, 99, 90, 80, 200}[i]
				limit := []int64{250000, 800000, 500000, 500000, 0}[i]
				createChannelSelectAutoGroupsChannel(t, db, id, group, info.OriginModelName)
				require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", id).Updates(map[string]any{"priority": priority, "tpm_limit": limit}).Error)
				require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ?", id).Update("priority", priority).Error)
				if id < 5 {
					snapshot.Rules = append(snapshot.Rules, model.ContractEntityRule{ChannelId: id, RouteGroup: group, PublicModel: info.OriginModelName, RatioUnits: 100000000})
				}
			}
			if cache {
				model.InitChannelCache()
			}
			c.Set(contractRequestKey, snapshot)
			second, err := model.CacheGetChannel(2)
			require.NoError(t, err)
			occupied, _, err := admitInputTokens(t.Context(), second, 600000)
			require.NoError(t, err)
			require.NotNil(t, occupied)
			param := &RetryParam{Ctx: c, ModelName: info.OriginModelName, TokenGroup: "default", RequestPath: c.Request.URL.Path}
			first, _, err := SelectCustomerContractChannel(param, true)
			require.NoError(t, err)
			require.Equal(t, 1, first.Id)
			var selected []int
			require.True(t, DeferChannelTPMSetup(c, first, info.OriginModelName, func(ch *model.Channel) *types.NewAPIError {
				selected = append(selected, ch.Id)
				return nil
			}))
			require.Nil(t, PrepareChannelTPM(c, info))
			assert.Equal(t, []int{3}, selected)
			assert.Equal(t, "vip", info.UsingGroup)
			assert.Zero(t, RequestPolicy(c).Attempts)
			assert.Zero(t, param.GetRetry())
			MarkChannelTPMDispatch(c)
			ReleaseUnstartedChannelTPM(c)
			param.IncreaseRetry()
			next, group, err := SelectRelayRetryChannel(param, info)
			require.NoError(t, err)
			require.NotNil(t, next)
			assert.Equal(t, 4, next.Id)
			assert.Equal(t, "vip", group)
			for _, id := range []int{3, 4} {
				channel, err := model.CacheGetChannel(id)
				require.NoError(t, err)
				more, _, err := admitInputTokens(t.Context(), channel, 1)
				require.NoError(t, err)
				assert.Nil(t, more)
			}
			ReleaseUnstartedChannelTPM(c)
			again, _, err := admitInputTokens(t.Context(), next, 500000)
			require.NoError(t, err)
			assert.NotNil(t, again, "the unsent retry should release only its own admission")
		})
	}
}

func TestChannelTPMPinnedAndPreparationFailure(t *testing.T) {
	setupTPMTest(t)
	ch := &model.Channel{Id: 21, TPMLimit: common.GetPointer(int64(100))}
	c, info := tpmTextRequest(100)
	require.True(t, DeferChannelTPMSetup(c, ch, info.OriginModelName, func(*model.Channel) *types.NewAPIError { return nil }))
	require.Nil(t, PrepareChannelTPM(c, info))
	for _, test := range []struct {
		input  int
		redis  bool
		status int
		code   string
	}{
		{100, true, 429, "tpm_limit_exceeded"}, {101, false, 429, "tpm_limit_exceeded"}, {100, false, 503, "tpm_capacity_unavailable"},
	} {
		common.RedisEnabled = test.redis
		other, r := tpmTextRequest(test.input)
		GetChannelConstraints(other).AddPin(dto.ChannelPin{Source: dto.PinSourceToken, ChannelId: 21})
		require.True(t, DeferChannelTPMSetup(other, ch, r.OriginModelName, func(*model.Channel) *types.NewAPIError {
			t.Fatal("must not initialize")
			return nil
		}))
		failure := PrepareChannelTPM(other, r)
		require.NotNil(t, failure)
		assert.Equal(t, test.status, failure.StatusCode)
		assert.Equal(t, test.code, string(failure.GetErrorCode()))
		if test.status == http.StatusServiceUnavailable {
			assert.Empty(t, other.Writer.Header().Get("Retry-After"))
		}
	}
	common.RedisEnabled = true
	ReleaseUnstartedChannelTPM(c)
	next, _, err := admitInputTokens(t.Context(), ch, 100)
	require.NoError(t, err)
	require.NotNil(t, next)
	ReleaseUnstartedChannelTPM(c)
	more, _, err := admitInputTokens(t.Context(), ch, 1)
	require.NoError(t, err)
	assert.Nil(t, more)
}

func TestChannelTPMAutoRetryScope(t *testing.T) {
	setupTPMTest(t)
	db := setupChannelSelectAutoGroupsTest(t)
	common.RetryTimes = 2
	for i, group := range []string{"vip", "default"} {
		createChannelSelectAutoGroupsChannel(t, db, i+1, group, "test-model")
	}
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 1).Update("tpm_limit", 50).Error)
	model.InitChannelCache()
	for _, cross := range []bool{false, true} {
		c, info := tpmTextRequest(100)
		info.UsingGroup = "vip"
		common.SetContextKey(c, constant.ContextKeyUserGroup, "default")
		common.SetContextKey(c, constant.ContextKeyTokenAutoGroups, []string{"vip", "default"})
		common.SetContextKey(c, constant.ContextKeyTokenCrossGroupRetry, cross)
		param := &RetryParam{Ctx: c, ModelName: info.OriginModelName, TokenGroup: "auto", Retry: common.GetPointer(1)}
		ch, group, err := SelectRelayRetryChannel(param, info)
		if !cross {
			require.Nil(t, ch)
			var failure *types.NewAPIError
			require.ErrorAs(t, err, &failure)
			assert.Equal(t, 429, failure.StatusCode)
			continue
		}
		require.NoError(t, err)
		require.NotNil(t, ch)
		assert.Equal(t, 2, ch.Id)
		assert.Equal(t, "default", group)
	}
}

func TestChannelTPMDisabledCountingAndProviderReferences(t *testing.T) {
	setupTPMTest(t)
	constant.CountToken = false
	c, info := tpmTextRequest(0)
	info.Request = &kitdto.GeneralOpenAIRequest{Prompt: strings.Repeat("hello ", 200000)}
	common.SetContextKey(c, constant.ContextKeyPromptTokens, 41)
	state := &channelTPMRequest{}
	state.measure(c, info)
	require.Greater(t, state.tokens, int64(10000))
	assert.Zero(t, info.GetEstimatePromptTokens())
	assert.Equal(t, 41, common.GetContextKeyInt(c, constant.ContextKeyPromptTokens))
	for _, tc := range []struct {
		req  kitdto.Request
		body string
	}{
		{&kitdto.GeneralOpenAIRequest{}, `{"messages":[{"role":"user","content":[{"type":"file","file":{"file_id":"attached"}}]}]}`},
		{&kitdto.ClaudeRequest{}, `{"messages":[{"role":"user","content":[{"type":"document","source":{"type":"file","file_id":"attached"}}]}]}`},
		{&kitdto.GeminiChatRequest{}, `{"cachedContent":"cached"}`},
		{&kitdto.OpenAIResponsesRequest{}, `{"previous_response_id":"previous","input":"hi"}`},
	} {
		require.NoError(t, common.UnmarshalJsonStr(tc.body, tc.req))
		info.Request = tc.req
		state = &channelTPMRequest{}
		state.measure(c, info)
		assert.True(t, state.fixed, tc.body)
		assert.True(t, state.unknown, tc.body)
	}
}

func TestChannelTPMNonTextAndPinnedPluginKeepNativeSetup(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		plugin       bool
	}{
		{"GET", "/v1/responses", false},
		{"POST", "/v1/responses", true},
		{"POST", "/v1/images/generations", false},
		{"POST", "/v1beta/models/text:embedContent", false},
		{"POST", "/v1/batches", false},
		{"POST", "/api/v3/contents/generations/tasks", false},
	} {
		c, _ := tpmTextRequest(1)
		c.Request = httptest.NewRequest(tc.method, tc.path, nil)
		if tc.plugin {
			c.Set(jsplugin.ContextKeyPinnedEndpoint, jsplugin.PinnedEndpoint{})
		}
		ch := &model.Channel{Id: 1, TPMLimit: common.GetPointer(int64(1))}
		assert.False(t, DeferChannelTPMSetup(c, ch, "test-model", nil), tc.path)
	}
}

func TestChannelTPMRedisUnavailableSkipsOnlyLimitedChannels(t *testing.T) {
	setupTPMTest(t)
	db := setupChannelSelectAutoGroupsTest(t)
	common.RedisEnabled = false
	c, info := tpmTextRequest(100)
	createChannelSelectAutoGroupsChannel(t, db, 2, "default", info.OriginModelName)
	model.InitChannelCache()
	ch := &model.Channel{Id: 1, TPMLimit: common.GetPointer(int64(200))}
	RequestPolicy(c).SessionMode = "strict"
	setChannelAffinityContext(c, channelAffinityMeta{SkipRetry: true})
	var selected int
	require.True(t, DeferChannelTPMSetup(c, ch, info.OriginModelName, func(ch *model.Channel) *types.NewAPIError {
		selected = ch.Id
		return nil
	}))
	require.Nil(t, PrepareChannelTPM(c, info))
	assert.Equal(t, 2, selected)
	assert.True(t, ShouldSkipRetryAfterChannelAffinityFailure(c))

	bound, request := tpmTextRequest(300)
	RequestPolicy(bound).SessionMode = "strict"
	setChannelAffinityContext(bound, channelAffinityMeta{SkipRetry: true})
	MarkChannelAffinityUsed(bound, "default", ch.Id)
	require.True(t, DeferChannelTPMSetup(bound, ch, request.OriginModelName, func(*model.Channel) *types.NewAPIError {
		t.Fatal("strict binding cannot migrate")
		return nil
	}))
	apiErr := PrepareChannelTPM(bound, request)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusTooManyRequests, apiErr.StatusCode)
}
