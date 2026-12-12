package model

import (
	"testing"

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
		got := task.OfficialVideoResult(TaskVideoResultPartVideo)
		require.Equal(t, raw, got)
	}
	for _, raw := range []string{
		"http://" + host + "/v", "https://" + host + ":444/v",
		"https://other.tos-cn-beijing.volces.com/v", "https://" + host + ".example.org/v",
		"https://name@" + host + "/v", "https://" + host + "@example.org/v",
		"https://example.org/" + host, "https://" + host + "/v#fragment",
		"https://" + host + "/v?bad=%zz",
		"https://" + host + "/", "https://" + host + "\\@example.org/v",
	} {
		task.PrivateData.ResultURL = raw
		got := task.OfficialVideoResult(TaskVideoResultPartVideo)
		assert.Empty(t, got, "%s", raw)
	}
	task.PrivateData.ResultURL = "https://" + host + "/v"
	task.PrivateData.AllowOfficialVideoResult = false
	old := task.OfficialVideoResult(TaskVideoResultPartVideo)
	assert.Empty(t, old)
}
