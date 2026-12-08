package controller

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChannelResponseFiltersSaveAndClear(t *testing.T) {
	rootID := setupChannelCreateTest(t)
	channel := model.Channel{
		Name: "upstream header filters", Group: "default", Models: "test-model",
		Type: constant.ChannelTypeOpenAI, Key: "test-channel-key",
		Setting: common.GetPointer(`{"upstream_response_header_filters":[" x-gm-* "," ","x-private"],"response_usage_filters":[" usage.cost "," ","usage.cache_read_input_tokens"],"future_setting":{"keep":true}}`),
	}
	createdPayload, err := common.Marshal(AddChannelRequest{Mode: "single", Channel: &channel})
	require.NoError(t, err)
	created := postAddChannel(t, rootID, common.RoleRootUser, string(createdPayload))
	require.Equal(t, http.StatusOK, created.Code)
	var result struct {
		Success bool `json:"success"`
		Data    struct {
			ID int `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(created.Body.Bytes(), &result))
	require.True(t, result.Success, created.Body.String())
	require.Positive(t, result.Data.ID)
	t.Cleanup(func() {
		_, err := model.BatchDeleteChannels([]int{result.Data.ID})
		require.NoError(t, err)
	})
	saved, err := model.GetChannelById(result.Data.ID, true)
	require.NoError(t, err)
	require.NotNil(t, saved.Setting)
	assert.JSONEq(t, `{"upstream_response_header_filters":["x-gm-*","x-private"],"response_usage_filters":["usage.cost","usage.cache_read_input_tokens"],"future_setting":{"keep":true}}`, *saved.Setting)
	assert.Equal(t, []string{"x-gm-*", "x-private"}, saved.GetSetting().UpstreamResponseHeaderFilters)

	for _, test := range []struct {
		setting string
		key     string
	}{
		{setting: `{"upstream_response_header_filters":["x-*-private"]}`, key: "Use a header name or a prefix ending in * on each line"},
		{setting: `{"upstream_response_header_filters":["*"]}`, key: "Use a header name or a prefix ending in * on each line"},
		{setting: `{"upstream_response_header_filters":"x-gm-*"}`, key: "Invalid channel settings format: {{error}}"},
		{setting: `{"response_usage_filters":["usage.*"]}`, key: "Use an exact usage field path on each line, such as usage.cost"},
	} {
		channel.Setting = &test.setting
		invalidCreatePayload, err := common.Marshal(AddChannelRequest{Mode: "single", Channel: &channel})
		require.NoError(t, err)
		invalidCreate := postAddChannel(t, rootID, common.RoleRootUser, string(invalidCreatePayload))
		require.Contains(t, invalidCreate.Body.String(), `"success":false`)
		require.Contains(t, invalidCreate.Body.String(), `"message_key":"`+test.key+`"`)
	}

	update := map[string]any{"id": saved.Id, "type": saved.Type, "setting": `{"response_usage_filters":["content.cost"]}`}
	invalidUpdatePayload, err := common.Marshal(update)
	require.NoError(t, err)
	invalidUpdate := putUpdateChannel(t, rootID, common.RoleRootUser, string(invalidUpdatePayload))
	require.Contains(t, invalidUpdate.Body.String(), `"success":false`)
	unchanged, err := model.GetChannelById(saved.Id, true)
	require.NoError(t, err)
	assert.Equal(t, saved.Setting, unchanged.Setting)

	update["setting"] = `{"future_setting":{"keep":true}}`
	clearPayload, err := common.Marshal(update)
	require.NoError(t, err)
	cleared := putUpdateChannel(t, rootID, common.RoleRootUser, string(clearPayload))
	require.Contains(t, cleared.Body.String(), `"success":true`, cleared.Body.String())
	updated, err := model.GetChannelById(saved.Id, true)
	require.NoError(t, err)
	assert.Empty(t, updated.GetSetting().UpstreamResponseHeaderFilters)
	assert.Empty(t, updated.GetSetting().ResponseUsageFilters)
}
