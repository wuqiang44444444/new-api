package relay

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGeminiRequestMapsModelWithoutLoggingBody(t *testing.T) {
	const prompt = "private-prompt-for-log-regression"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.True(t, strings.HasSuffix(r.URL.Path, "/models/copilot/gemini-private:generateContent"))
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Contains(t, string(body), prompt)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		_, _ = io.WriteString(w, `{"error":{"code":413,"message":"Request payload is too large","status":"INVALID_ARGUMENT"}}`)
	}))
	t.Cleanup(upstream.Close)
	service.InitHttpClient()

	var logs bytes.Buffer
	previousDebug := common.DebugEnabled
	common.DebugEnabled = true
	common.LogWriterMu.Lock()
	previousWriter := gin.DefaultErrorWriter
	gin.DefaultErrorWriter = &logs
	common.LogWriterMu.Unlock()
	t.Cleanup(func() {
		common.DebugEnabled = previousDebug
		common.LogWriterMu.Lock()
		gin.DefaultErrorWriter = previousWriter
		common.LogWriterMu.Unlock()
	})

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-public:generateContent", nil)
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeGemini)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
	c.Set("model_mapping", `{"gemini-public":"copilot/gemini-private"}`)
	info := &relaycommon.RelayInfo{
		OriginModelName: "gemini-public",
		RelayFormat:     types.RelayFormatGemini,
		Request: &dto.GeminiChatRequest{
			Contents: []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: prompt}}}},
		},
	}

	apiError := GeminiHelper(c, info)
	require.NotNil(t, apiError)
	assert.Equal(t, http.StatusRequestEntityTooLarge, apiError.StatusCode)
	assert.Equal(t, "INVALID_ARGUMENT", apiError.GeminiStatus)
	assert.Equal(t, "Request payload is too large", apiError.Error())
	assert.NotContains(t, logs.String(), prompt)
}
