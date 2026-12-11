package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLogModelDiagnosticsVisibility(t *testing.T) {
	for _, tc := range []struct {
		name, path, plugin string
	}{
		{name: "create with frozen route", path: "/api/v3/contents/generations/tasks"},
		{name: "settlement with frozen Seedance plugin", plugin: "seedance-link"},
		{name: "settlement with frozen MiniMax plugin", plugin: "minimax-link"},
		{name: "native video", path: "/v1/videos"},
		{name: "native chat", path: "/v1/chat/completions"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			values := map[string]any{
				"request_path": tc.path, "is_model_mapped": true,
				"upstream_model_name": "mapped-video", "model_price": 0.04,
				"response_model": map[string]any{"requested_model": "customer", "returned_model": "provider-returned"},
				"admin_info":     map[string]any{"task_plugin": map[string]any{"key": tc.plugin}},
			}
			if tc.name != "native chat" {
				values["task_id"] = "video-task"
			}
			other := common.MapToJsonStr(values)
			userLog := &Log{Other: other}
			formatUserLogs([]*Log{userLog}, 0)
			projected, err := common.StrToMap(userLog.Other)
			require.NoError(t, err)
			assert.Equal(t, values["task_id"], projected["task_id"])
			assert.Equal(t, 0.04, projected["model_price"])
			assert.NotContains(t, projected, "upstream_model_name")
			assert.NotContains(t, projected, "is_model_mapped")
			assert.NotContains(t, projected, "response_model")
			adminLog := &Log{Other: other}
			FormatAdminLogs([]*Log{adminLog})
			assert.Contains(t, adminLog.Other, "mapped-video")
			assert.Contains(t, adminLog.Other, "provider-returned")
		})
	}
}
