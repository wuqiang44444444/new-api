package service

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClientResponseUsesChannelUpstreamHeaderFilters(t *testing.T) {
	const requestID = "local-request"
	const upstreamID = "upstream-request"
	const payload = `{"ok":true}`
	for _, test := range []struct {
		name          string
		rules         []string
		wantMatched   string
		wantExact     string
		wantCORS      string
		wantRequestID string
	}{
		{
			name: "configured channel", rules: []string{"x-GM-*", "x-private"},
			wantCORS: "x-request-id, request-id", wantRequestID: upstreamID,
		},
		{
			name: "unconfigured channel", wantMatched: "diagnostic", wantExact: "internal",
			wantCORS: "X-GM-Request-ID, x-request-id", wantRequestID: upstreamID,
		},
		{
			name: "all exposed fields filtered", rules: []string{"x-gm-*", "x-private", "x-request-id", "request-id"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			c.Header(common.RequestIdKey, requestID)
			common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{UpstreamResponseHeaderFilters: test.rules})
			response := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header)}
			response.Header.Set(common.RequestIdKey, upstreamID)
			response.Header.Set("Request-Id", upstreamID)
			response.Header.Set("X-Gm-Request-Id", "diagnostic")
			response.Header.Set("X-Private", "internal")
			response.Header.Set("X-Private-Public", "kept")
			response.Header.Set("Access-Control-Allow-Origin", "*")
			response.Header.Add("Access-Control-Expose-Headers", "X-GM-Request-ID, x-request-id")
			response.Header.Add("Access-Control-Expose-Headers", "x-gm-absent, request-id")
			before := response.Header.Clone()

			IOCopyBytesGracefully(c, response, []byte(payload))

			result := recorder.Result()
			t.Cleanup(func() { require.NoError(t, result.Body.Close()) })
			require.Equal(t, http.StatusOK, result.StatusCode)
			assert.JSONEq(t, payload, recorder.Body.String())
			assert.Equal(t, requestID, result.Header.Get(common.RequestIdKey))
			assert.Equal(t, upstreamID, c.GetString(common.UpstreamRequestIdKey))
			assert.Equal(t, test.wantMatched, result.Header.Get("X-Gm-Request-Id"))
			assert.Equal(t, test.wantExact, result.Header.Get("X-Private"))
			assert.Equal(t, "kept", result.Header.Get("X-Private-Public"))
			assert.Equal(t, test.wantRequestID, result.Header.Get("Request-Id"))
			assert.Equal(t, "*", result.Header.Get("Access-Control-Allow-Origin"))
			if test.wantCORS == "" {
				assert.Empty(t, result.Header.Values("Access-Control-Expose-Headers"))
			} else {
				assert.Equal(t, []string{test.wantCORS}, result.Header.Values("Access-Control-Expose-Headers"))
			}
			assert.Equal(t, before, response.Header)
		})
	}
}
