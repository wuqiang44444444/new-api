package controller

import (
	"os"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBatchRequestSettingsUseBoundPluginCapabilities(t *testing.T) {
	db := setupAssetTenantControllerTestDB(t)
	_, err := jsplugin.DefaultRegistry.Register(`export const meta = {apiVersion:1, key:"batch-ws", name:"Batch", version:"1.0.0", author:{name:"Test"}, relay:[{incoming_path:"/v1/responses",upstream_path:"/responses"}]};`, jsplugin.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { jsplugin.DefaultRegistry.Unregister("batch-ws") })
	channels := []model.Channel{
		{Name: "native", Type: constant.ChannelTypeOpenAI, Models: "alpha", Group: "default", Key: "private-fixture"},
		{Name: "plugin", Type: constant.ChannelTypeTaskPlugin, Models: "beta", Group: "default", Key: "private-fixture", BaseURL: common.GetPointer("https://example.invalid"), Setting: common.GetPointer(`{"task_plugin_key":"batch-ws"}`), OtherSettings: `{"future":"kept","plugin_routes":{"unknown":false}}`},
	}
	require.NoError(t, db.Create(&channels).Error)
	body := gin.H{"ids": []int{channels[0].Id, channels[1].Id}, "fields": gin.H{"allow_service_tier": true, "responses_websocket_enabled": true}}
	out := bulkRequest(t, BatchSetChannelRequestSettings, body)
	require.True(t, out.Success, out.Error)
	plugin, err := model.GetChannelById(channels[1].Id, true)
	require.NoError(t, err)
	assert.True(t, plugin.GetSetting().ResponsesWebSocketEnabled)
	assert.Equal(t, "batch-ws", plugin.GetSetting().TaskPluginKey)
	assert.JSONEq(t, `{"future":"kept","plugin_routes":{"unknown":false},"allow_service_tier":true}`, plugin.OtherSettings)
}

func TestBatchRequestSettingsRejectAmbiguousPluginBindings(t *testing.T) {
	db := setupAssetTenantControllerTestDB(t)
	config := `{"request_plugins":[],"REQUEST_PLUGINS":["old"]}`
	ch := model.Channel{Name: "ambiguous", Type: 1, Models: "alpha", Group: "default", Key: "private-fixture", Setting: &config}
	require.NoError(t, db.Create(&ch).Error)
	body := gin.H{"ids": []int{ch.Id}, "fields": gin.H{"thinking_to_content": true}}
	assert.Equal(t, "setting", bulkRequest(t, BatchSetChannelRequestSettings, body).Error)
	after, err := model.GetChannelById(ch.Id, true)
	require.NoError(t, err)
	assert.Equal(t, config, *after.Setting)
}

func TestPendingChannelRejectsPluginSwitchBeforeCredentialWrite(t *testing.T) {
	db := setupAssetTenantControllerTestDB(t)
	_, err := jsplugin.DefaultRegistry.Register(`export const meta = {apiVersion:1, key:"review-switch", name:"Review", version:"1.0.0", author:{name:"Test"}, relay:[{incoming_path:"/v1/responses",upstream_path:"/responses"}]};`, jsplugin.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { jsplugin.DefaultRegistry.Unregister("review-switch") })
	ch := model.Channel{Type: constant.ChannelTypeOpenAI, Name: "pending", Status: common.ChannelStatusManuallyDisabled, Models: "alpha", Group: "default", Key: "private-fixture"}
	require.NoError(t, db.Create(&ch).Error)
	require.NoError(t, db.Table("channels").Where("id = ?", ch.Id).Update("review_status", model.ChannelReviewPending).Error)
	payload, err := common.Marshal(gin.H{"id": ch.Id, "type": constant.ChannelTypeTaskPlugin, "key": "new-fixture", "name": "plugin", "models": "alpha", "base_url": "https://example.invalid", "setting": `{"task_plugin_key":"review-switch"}`})
	require.NoError(t, err)
	rec := putUpdateChannel(t, 1, common.RoleRootUser, string(payload))
	var response bulkResponse
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &response))
	assert.False(t, response.Success)
	after, err := model.GetChannelById(ch.Id, true)
	require.NoError(t, err)
	assert.True(t, after.Key == ch.Key, "a rejected change must not replace the channel credential")
	assert.Equal(t, ch.Type, after.Type)
	assert.Equal(t, model.ChannelReviewPending, after.ReviewStatus)
}

func TestBatchRequestSettingsPreserveIndividualChannels(t *testing.T) {
	for _, kind := range []string{"sqlite", "postgres", "mysql"} {
		t.Run(kind, func(t *testing.T) {
			if kind == "sqlite" {
				db := setupAssetTenantControllerTestDB(t)
				require.NoError(t, db.AutoMigrate(&model.SystemTask{}))
			} else {
				dsn := os.Getenv(map[string]string{"postgres": "TEST_POSTGRES_DSN", "mysql": "TEST_MYSQL_DSN"}[kind])
				if dsn == "" {
					t.Skip("no isolated database configured")
				}
				modelManagementDB(t, kind, dsn)
			}
			checkBatchRequestSettings(t)
		})
	}
}

func checkBatchRequestSettings(t *testing.T) {
	t.Helper()
	items := []gin.H{
		{"action": "create", "name": "azure", "type": 3, "other": "v1", "base_url": "https://example.invalid", "key": "private-fixture", "models": []string{"alpha"}, "system_prompt": "first"},
		{"action": "create", "name": "open", "type": 1, "key": "private-fixture", "models": []string{"beta"}, "system_prompt": "second"},
	}
	out := bulkRequest(t, ApplyChannelBulk, gin.H{"items": items})
	require.True(t, out.Success)
	ids := []int{out.Results[0].ID, out.Results[1].ID}
	require.True(t, bulkRequest(t, BatchSetChannelProxy, gin.H{"ids": ids[:1], "proxy": "http://localhost:8080"}).Success)
	patch := gin.H{
		"status_code_mapping":              gin.H{"429": "503"},
		"param_override":                   gin.H{"temperature": 0},
		"header_override":                  gin.H{"X-Trace": "yes"},
		"upstream_response_header_filters": []string{" X-Gm-* "},
		"response_usage_filters":           []string{"usage.cost"},
		"thinking_to_content":              true,
	}
	out = bulkRequest(t, BatchSetChannelRequestSettings, gin.H{"ids": ids, "fields": patch})
	require.True(t, out.Success, out.Error)
	assert.Equal(t, 2, out.Count)
	for i, id := range ids {
		ch, err := model.GetChannelById(id, true)
		require.NoError(t, err)
		assert.Equal(t, model.ChannelReviewPending, ch.ReviewStatus)
		assert.Equal(t, common.ChannelStatusManuallyDisabled, ch.Status)
		assert.JSONEq(t, `{"429":"503"}`, ch.GetStatusCodeMapping())
		assert.JSONEq(t, `{"temperature":0}`, *ch.ParamOverride)
		assert.JSONEq(t, `{"X-Trace":"yes"}`, *ch.HeaderOverride)
		settings := ch.GetSetting()
		assert.Equal(t, items[i]["system_prompt"], settings.SystemPrompt)
		assert.Equal(t, []string{"http://localhost:8080", ""}[i], settings.Proxy)
		assert.True(t, settings.ThinkingToContent)
		assert.Equal(t, []string{"X-Gm-*"}, settings.UpstreamResponseHeaderFilters)
		assert.Equal(t, []string{"usage.cost"}, settings.ResponseUsageFilters)
	}
	require.True(t, bulkRequest(t, BatchSetChannelRequestSettings, gin.H{"ids": ids, "fields": gin.H{"thinking_to_content": false, "header_override": gin.H{}, "response_usage_filters": []string{}}}).Success)
	for _, id := range ids {
		ch, err := model.GetChannelById(id, true)
		require.NoError(t, err)
		assert.False(t, ch.GetSetting().ThinkingToContent)
		assert.Empty(t, ch.GetSetting().ResponseUsageFilters)
		assert.Empty(t, ch.GetHeaderOverride())
		assert.Empty(t, bulkText(ch.HeaderOverride))
		assert.JSONEq(t, `{"temperature":0}`, *ch.ParamOverride)
	}
	clear := gin.H{"status_code_mapping": gin.H{}, "param_override": gin.H{}}
	require.True(t, bulkRequest(t, BatchSetChannelRequestSettings, gin.H{"ids": ids, "fields": clear}).Success)
	for _, id := range ids {
		ch, err := model.GetChannelById(id, true)
		require.NoError(t, err)
		assert.Empty(t, bulkText(ch.ParamOverride))
		assert.Empty(t, ch.GetStatusCodeMapping())
	}
	update := gin.H{"action": "update", "id": ids[1], "base_url": "https://changed.invalid", "key": "new-fixture"}
	assert.True(t, bulkRequest(t, ApplyChannelBulk, gin.H{"items": []gin.H{update}}).Success)
}

func TestBatchRequestSettingsRejectWholeSelection(t *testing.T) {
	db := setupAssetTenantControllerTestDB(t)
	channels := []model.Channel{
		{Name: "one", Type: 1, Group: "default", Models: "alpha", Key: "private-fixture", OtherSettings: `{"future":true}`},
		{Name: "two", Type: 14, Group: "default", Models: "beta", Key: "private-fixture"},
	}
	require.NoError(t, db.Create(&channels).Error)
	ids := []int{channels[0].Id, channels[1].Id}
	for _, op := range []gin.H{
		{"mode": "set_header", "path": "Authorization", "value": "Bearer private-fixture"},
		{"mode": "copy_header", "from": "Cookie", "to": "X-Trace"},
		{"mode": "pass_headers", "value": []string{"X-Test", "Api-Key"}},
		{"mode": "sync_fields", "from": "header:X-API-Key", "to": "body:trace"},
	} {
		body := gin.H{"ids": ids, "fields": gin.H{"param_override": gin.H{"operations": []gin.H{op}}}}
		assert.Equal(t, "param_override", bulkRequest(t, BatchSetChannelRequestSettings, body).Error)
		create := gin.H{"action": "create", "type": 1, "name": "invalid", "models": []string{"alpha"}, "key": "private-fixture", "param_override": gin.H{"operations": []gin.H{op}}}
		out := bulkRequest(t, ApplyChannelBulk, gin.H{"items": []gin.H{create}})
		require.Len(t, out.Results, 1)
		assert.Equal(t, "param_override", out.Results[0].Error)
	}
	for _, fields := range []gin.H{{}, {"disable_store": true}, {"key": "private-fixture"}, {"request_plugins": nil}, {"response_usage_filters": []string{"usage.*"}}, {"status_code_mapping": gin.H{"600": "500"}}, {"header_override": gin.H{"Authorization": "private-fixture"}}, {"pass_through_body_enabled": nil}} {
		assert.False(t, bulkRequest(t, BatchSetChannelRequestSettings, gin.H{"ids": ids, "fields": fields}).Success)
	}
	limited := func(c *gin.Context) {
		c.Set("use_access_token", true)
		c.Set("access_token_scopes", []string{"channel:read", "channel:write", "channel:sensitive_write"})
		BatchSetChannelRequestSettings(c)
	}
	assert.Equal(t, "permission", bulkRequest(t, limited, gin.H{"ids": ids, "fields": gin.H{"request_plugins": []string{}}}).Error)
	ch, err := model.GetChannelById(ids[0], true)
	require.NoError(t, err)
	assert.JSONEq(t, `{"future":true}`, ch.OtherSettings)
	require.True(t, bulkRequest(t, BatchSetChannelRequestSettings, gin.H{"ids": ids, "fields": gin.H{"allow_service_tier": true}}).Success)
	ch, err = model.GetChannelById(ids[0], true)
	require.NoError(t, err)
	assert.JSONEq(t, `{"future":true,"allow_service_tier":true}`, ch.OtherSettings)
}
