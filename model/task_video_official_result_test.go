package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOfficialVideoResultAcceptsOnlyExactOutputHosts(t *testing.T) {
	const host = "ark-acg-cn-beijing.tos-cn-beijing.volces.com"
	task := videoResultTestTask("task_official", constant.ChannelTypeSeedanceLink)
	task.PrivateData.AllowOfficialVideoResult = true
	for _, raw := range []string{
		"https://ark-content-generation-cn-beijing.tos-cn-beijing.volces.com/result.mp4",
		"https://ark-content-generation-ap-southeast-1.tos-ap-southeast-1.volces.com/result.mp4",
		"https://" + host + ":443/a%2Fb?X-Tos-Expires=60&X-Tos-Date=20261210T000000Z",
	} {
		task.PrivateData.ResultURL = raw
		got, _ := task.OfficialVideoResult(TaskVideoResultPartVideo)
		require.Equal(t, raw, got)
	}
	_, expiry := task.OfficialVideoResult(TaskVideoResultPartVideo)
	assert.Equal(t, time.Date(2026, 12, 10, 0, 1, 0, 0, time.UTC).Unix(), expiry)
	for _, raw := range []string{
		"http://" + host + "/v", "https://" + host + ":444/v",
		"https://other.tos-cn-beijing.volces.com/v", "https://" + host + ".example.org/v",
		"https://name@" + host + "/v", "https://" + host + "@example.org/v",
		"https://example.org/" + host, "https://" + host + "/v#fragment",
		"https://" + host + "/v?X-Tos-Expires=not-a-number",
		"https://" + host + "/", "https://" + host + "\\@example.org/v",
	} {
		task.PrivateData.ResultURL = raw
		got, _ := task.OfficialVideoResult(TaskVideoResultPartVideo)
		assert.Empty(t, got, "%s", raw)
	}
	task.PrivateData.ResultURL = "https://" + host + "/v"
	_, expiry = task.OfficialVideoResult(TaskVideoResultPartVideo)
	assert.Zero(t, expiry, "a task polling timestamp cannot date an upstream signature")
	task.PrivateData.AllowOfficialVideoResult = false
	old, _ := task.OfficialVideoResult(TaskVideoResultPartVideo)
	assert.Empty(t, old)
}
