package service

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGeminiRelayErrorPreservesPublicEnvelope(t *testing.T) {
	for _, tc := range []struct {
		name        string
		body        string
		httpStatus  int
		mapping     string
		wantCode    int
		wantStatus  string
		wantMessage string
	}{
		{"payload too large", `{"error":{"code":413,"message":"Request payload is too large","status":"INVALID_ARGUMENT"}}`, 413, "", 413, "INVALID_ARGUMENT", "Request payload is too large"},
		{"upstream status and model name", `{"error":{"code":400,"message":"copilot/gemini-private rejected input","status":"FAILED_PRECONDITION"}}`, 400, "", 400, "FAILED_PRECONDITION", "copilot/gemini-private rejected input"},
		{"status remap", `{"error":{"code":400,"message":"Request failed","status":"FAILED_PRECONDITION"}}`, 400, `{"400":503}`, 503, "UNAVAILABLE", "Request failed"},
		{"other upstream envelope", `{"error":{"message":"Request failed","type":"upstream_error"}}`, 429, "", 429, "RESOURCE_EXHAUSTED", "Request failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := &http.Response{StatusCode: tc.httpStatus, Body: io.NopCloser(strings.NewReader(tc.body))}
			apiError := GeminiRelayError(t.Context(), resp, tc.mapping)
			require.Equal(t, tc.wantCode, apiError.StatusCode)
			got := GeminiErrorResponse(apiError).Error
			assert.Equal(t, tc.wantCode, got.Code)
			assert.Equal(t, tc.wantStatus, got.Status)
			assert.Equal(t, tc.wantMessage, got.Message)
		})
	}
}
