package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/request_plugin_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChannelBulkCreateRequestAndResponseSettings(t *testing.T) {
	db := setupAssetTenantControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.SystemTask{}))
	previous, err := common.Marshal(request_plugin_setting.GetInstances())
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{request_plugin_setting.InstancesOption: string(previous)}))
	})
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		request_plugin_setting.InstancesOption: `[{"id":"first"},{"id":"second"}]`,
	}))
	items := []gin.H{
		{
			"action": "create", "type": 1, "name": "openai", "key": "private-fixture", "models": []string{"alpha"},
			"priority": -2, "weight": 0, "status_code_mapping": gin.H{"429": "503"},
			"param_override":  gin.H{"operations": []gin.H{{"path": "temperature", "mode": "set", "value": 0}}},
			"header_override": gin.H{"X-Trace": "{client_header:X-Trace}", "re:^x-test-": true},
			"request_plugins": []string{"second", "first"}, "upstream_response_header_filters": []string{" X-Rate-* ", "Server"},
			"response_usage_filters": []string{"usage.cost", "usage.details.cost"},
			"force_format":           true, "thinking_to_content": true, "pass_through_body_enabled": false,
			"system_prompt": "  private-fixture\n", "system_prompt_override": true,
			"allow_service_tier": true, "allow_safety_identifier": true, "allow_include_obfuscation": true,
			"disable_store": true, "allow_inference_geo": true,
		},
		{
			"action": "create", "type": 14, "name": "anthropic", "key": "private-fixture", "models": []string{"beta"},
			"allow_speed": true, "allow_inference_geo": true, "claude_beta_query": true, "pass_through_body_enabled": true,
		},
		{
			"action": "create", "type": 60, "name": "gateway", "key": "private-fixture", "models": []string{"gamma"},
			"base_url": "https://example.invalid", "allow_speed": true, "disable_store": true, "responses_websocket_enabled": true,
		},
	}
	request := gin.H{"items": items}
	withToken := func(c *gin.Context) {
		c.Set("use_access_token", true)
		c.Set("access_token_scopes", []string{"channel:sensitive_write", "task_plugin:bind"})
		ApplyChannelBulk(c)
	}
	out := bulkRequest(t, withToken, request)
	require.True(t, out.Success, out.Results)
	require.Len(t, out.Results, 3)
	first, err := model.GetChannelById(out.Results[0].ID, true)
	require.NoError(t, err)
	assert.EqualValues(t, -2, first.GetPriority())
	assert.Equal(t, 0, first.GetWeight())
	assert.JSONEq(t, `{"429":"503"}`, first.GetStatusCodeMapping())
	require.NotNil(t, first.ParamOverride)
	assert.JSONEq(t, `{"operations":[{"path":"temperature","mode":"set","value":0}]}`, *first.ParamOverride)
	assert.Equal(t, map[string]any{"X-Trace": "{client_header:X-Trace}", "re:^x-test-": true}, first.GetHeaderOverride())
	setting := first.GetSetting()
	assert.Equal(t, []string{"second", "first"}, setting.RequestPlugins)
	assert.Equal(t, []string{"X-Rate-*", "Server"}, setting.UpstreamResponseHeaderFilters)
	assert.Equal(t, []string{"usage.cost", "usage.details.cost"}, setting.ResponseUsageFilters)
	assert.True(t, setting.ForceFormat)
	assert.True(t, setting.ThinkingToContent)
	assert.False(t, setting.PassThroughBodyEnabled)
	assert.Equal(t, items[0]["system_prompt"], setting.SystemPrompt)
	assert.True(t, setting.SystemPromptOverride)
	other := first.GetOtherSettings()
	assert.True(t, other.AllowServiceTier)
	assert.True(t, other.AllowSafetyIdentifier)
	assert.True(t, other.AllowIncludeObfuscation)
	assert.True(t, other.DisableStore)
	assert.True(t, other.AllowInferenceGeo)
	second, err := model.GetChannelById(out.Results[1].ID, true)
	require.NoError(t, err)
	assert.True(t, second.GetOtherSettings().AllowSpeed)
	assert.True(t, second.GetOtherSettings().AllowInferenceGeo)
	assert.True(t, second.GetOtherSettings().ClaudeBetaQuery)
	assert.True(t, second.GetSetting().PassThroughBodyEnabled)
	assert.Empty(t, second.GetSetting().RequestPlugins)
	third, err := model.GetChannelById(out.Results[2].ID, true)
	require.NoError(t, err)
	assert.True(t, third.GetOtherSettings().AllowSpeed)
	assert.True(t, third.GetOtherSettings().DisableStore)
	assert.True(t, third.GetSetting().ResponsesWebSocketEnabled)
}

func TestChannelBulkDiscoveryUsesOverridesAndPreservesFilters(t *testing.T) {
	db := setupAssetTenantControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.SystemTask{}))
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/models", r.URL.Path)
		assert.Equal(t, "test-team", r.Header.Get("X-Team"))
		assert.Equal(t, "Bearer private-fixture", r.Header.Get("Authorization"))
		assert.Empty(t, r.Header.Get("X-Trace"))
		_, _ = w.Write([]byte(`{"data":[{"id":"discovered"}]}`))
	}))
	defer upstream.Close()
	item := gin.H{
		"action": "create", "type": 1, "name": "auto", "key": "private-fixture", "base_url": upstream.URL, "model_source": "auto",
		"header_override":        gin.H{"X-Team": "test-team", "Authorization": "Bearer {api_key}", "X-Trace": "{client_header:X-Trace}"},
		"response_usage_filters": []string{"usage.cost"}, "allow_service_tier": true,
	}
	out := bulkRequest(t, ApplyChannelBulk, gin.H{"items": []gin.H{item}})
	require.True(t, out.Success, out.Results)
	require.Len(t, out.Results, 1)
	saved, err := model.GetChannelById(out.Results[0].ID, true)
	require.NoError(t, err)
	assert.Equal(t, model.ChannelReviewPending, saved.ReviewStatus)
	assert.Equal(t, "discovered", saved.Models)
	assert.Equal(t, "Bearer {api_key}", saved.GetHeaderOverride()["Authorization"])
	assert.Equal(t, []string{"usage.cost"}, saved.GetSetting().ResponseUsageFilters)
	assert.True(t, saved.GetOtherSettings().AllowServiceTier)
}

func TestChannelBulkInvalidRequestSettingsRejectWholeBatchBeforeDiscovery(t *testing.T) {
	db := setupAssetTenantControllerTestDB(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("invalid batch reached model discovery")
	}))
	defer upstream.Close()
	auto := gin.H{"action": "create", "type": 1, "name": "auto", "key": "private-fixture", "base_url": upstream.URL, "model_source": "auto"}
	for _, tc := range []struct {
		typ   int
		field string
		value any
		want  string
	}{
		{1, "param_override", []string{"invalid"}, "param_override"},
		{1, "header_override", gin.H{"X-Test": "a\r\nb"}, "header_override"},
		{1, "header_override", gin.H{"*": false}, "header_override"},
		{1, "header_override", gin.H{"re:[": true}, "header_override"},
		{1, "header_override", gin.H{"Authorization": "Bearer private-fixture"}, "header_override"},
		{1, "header_override", gin.H{"X-Trace": "{client_header:cOoKiE}"}, "header_override"},
		{1, "request_plugins", []string{"not-bound"}, "setting"},
		{1, "upstream_response_header_filters", []string{"*"}, "setting"},
		{1, "response_usage_filters", []string{"usage.*"}, "setting"},
		{1, "response_usage_filters", []any{nil}, "response_usage_filters"},
		{1, "system_prompt", false, "system_prompt"},
		{1, "pass_through_body_enabled", "false", "pass_through_body_enabled"},
		{1, "allow_speed", true, "allow_speed"},
		{14, "disable_store", true, "disable_store"},
		{14, "force_format", true, "force_format"},
		{14, "responses_websocket_enabled", true, "responses_websocket_enabled"},
		{43, "allow_service_tier", true, "allow_service_tier"},
		{1, "claude_beta_query", true, "claude_beta_query"},
		{1, "priority", 1.5, "priority"},
		{1, "weight", -1, "weight"},
	} {
		item := gin.H{"action": "create", "type": tc.typ, "name": "bad", "key": "private-fixture", "models": []string{"alpha"}, tc.field: tc.value}
		out := bulkRequest(t, ApplyChannelBulk, gin.H{"items": []gin.H{auto, item}})
		require.False(t, out.Success, tc.field)
		require.Len(t, out.Results, 2)
		assert.Equal(t, tc.want, out.Results[1].Error, tc.field)
	}
	limited := func(c *gin.Context) {
		c.Set("use_access_token", true)
		c.Set("access_token_scopes", []string{"channel:sensitive_write"})
		ApplyChannelBulk(c)
	}
	auto["request_plugins"] = []string{"instance"}
	denied := bulkRequest(t, limited, gin.H{"items": []gin.H{auto}})
	require.Len(t, denied.Results, 1)
	assert.Equal(t, "permission", denied.Results[0].Error)
	var count int64
	require.NoError(t, db.Model(&model.Channel{}).Count(&count).Error)
	assert.Zero(t, count)
}
