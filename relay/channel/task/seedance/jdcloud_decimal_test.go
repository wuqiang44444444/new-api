package seedance

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestJDCloudDecimalUsageBoundary(t *testing.T) {
	const base = `{"id":"test","status":"succeeded","duration":"4","frames_per_second":"24",`
	for _, tc := range []struct {
		name, usage string
		valid       bool
	}{
		{"zero", `"completion_tokens":"0"`, true},
		{"overflow", `"completion_tokens":"2147483648"`, false},
		{"fraction", `"completion_tokens":"2.5"`, false},
		{"exponent", `"completion_tokens":1e2`, false},
		{"whitespace", `"completion_tokens":" 2"`, false},
		{"leading zero", `"completion_tokens":"02"`, false},
		{"negative", `"completion_tokens":"-2"`, false},
		{"contradiction", `"completion_tokens":"5","total_tokens":"4"`, false},
		{"total only", `"total_tokens":"2"`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire, err := normalizeJDCloudDecimalFields([]byte(base + `"usage":{` + tc.usage + `}}`))
			require.NoError(t, err)
			normalized, err := normalizeOfficialTaskUsage(wire, "test")
			require.NoError(t, err)
			var result responseTask
			require.NoError(t, common.Unmarshal(normalized, &result))
			assert.Equal(t, 24, result.FramesPerSecond)
			assert.Equal(t, "succeeded", result.Status)
			if tc.valid {
				require.NotNil(t, result.Usage)
				require.NotNil(t, result.Usage.CompletionTokens)
				assert.Zero(t, *result.Usage.CompletionTokens)
			} else {
				assert.Nil(t, result.Usage)
			}
		})
	}
	_, err := normalizeJDCloudDecimalFields([]byte(base + `"framespersecond":30}`))
	require.Error(t, err)
	raw := []byte(`{"id":"test","status":"succeeded","duration":4,"usage":{"completion_tokens":"9"}}`)
	unchanged, err := normalizeJDCloudDecimalFields(raw)
	require.NoError(t, err)
	normalized, err := normalizeOfficialTaskUsage(unchanged, "test")
	require.NoError(t, err)
	assert.NotContains(t, string(normalized), "completion_tokens")
}
