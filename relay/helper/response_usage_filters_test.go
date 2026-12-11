package helper

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestOpenAIStreamDeliveryFiltersExactUsagePaths(t *testing.T) {
	for _, name := range []string{"chat completions", "responses", "image events"} {
		t.Run(name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
			common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{
				ResponseUsageFilters: []string{"usage.cost", "usage.cost_nano_usd", "usage.input_tokens_details.removable"},
			})
			const usage = `"usage":{"cost":0.1,"cost_nano_usd":100000000,"Cost":2,"input_tokens":20,"input_tokens_details":{"cached_tokens":5,"removable":5}}`
			const wantUsage = `"usage":{"Cost":2,"input_tokens":20,"input_tokens_details":{"cached_tokens":5}}`
			var expected string
			switch name {
			case "responses":
				data := `{"type":"response.completed","cost":9,"response":{` + usage + `}}`
				require.NoError(t, ResponseChunkData(c, dto.ResponsesStreamResponse{Type: "response.completed"}, data))
				require.Contains(t, recorder.Body.String(), "event: response.completed")
				expected = `{"type":"response.completed","cost":9,"response":{` + wantUsage + `}}`
			case "image events":
				data := `{"type":"image_generation.completed",` + usage + `}`
				require.NoError(t, ResponseChunkData(c, dto.ResponsesStreamResponse{Type: "image_generation.completed"}, data))
				require.Contains(t, recorder.Body.String(), "event: image_generation.completed")
				expected = `{"type":"image_generation.completed",` + wantUsage + `}`
			default:
				require.NoError(t, StringData(c, `{`+usage+`}`))
				Done(c)
				require.Contains(t, recorder.Body.String(), "data: [DONE]")
				expected = `{` + wantUsage + `}`
			}
			_, data, ok := strings.Cut(recorder.Body.String(), "data: ")
			require.True(t, ok)
			frame, _, _ := strings.Cut(data, "\n")
			require.JSONEq(t, expected, frame)
		})
	}
}

func TestClaudeStreamFiltersUsageAndDelimitsEachEvent(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{
		ResponseUsageFilters: []string{"usage.cost"},
	})
	const start = `{"type":"message_start","message":{"usage":{"input_tokens":20,"cost":1}}}`
	const delta = `{"type":"message_delta","usage":{"output_tokens":4,"cost":2}}`

	ClaudeChunkData(c, dto.ClaudeResponse{Type: "message_start"}, start)
	ClaudeChunkData(c, dto.ClaudeResponse{Type: "message_delta"}, delta)

	require.Equal(t, "event: message_start\n"+
		"data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":20}}}\n\n"+
		"event: message_delta\n"+
		"data: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":4}}\n\n",
		recorder.Body.String())
}
