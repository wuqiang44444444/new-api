package model

import (
	"net/url"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
)

// OfficialVideoResult validates the frozen task and exact output host.
// The delivery window is independent of the upstream signature.
func (t *Task) OfficialVideoResult(part string) string {
	if t == nil || !t.PrivateData.AllowOfficialVideoResult || t.Status != TaskStatusSuccess ||
		t.ClientDeletedAt != 0 || t.ClientProtocol != TaskClientProtocolModelArkV3 ||
		string(t.Platform) != strconv.Itoa(constant.ChannelTypeSeedanceLink) {
		return ""
	}
	var raw string
	switch part {
	case TaskVideoResultPartVideo:
		raw = t.PrivateData.ResultURL
	case TaskVideoResultPartLastFrame:
		raw = t.VideoLastFrameURL()
	default:
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Path == "" || u.Path == "/" ||
		strings.ContainsAny(raw, "\\# \t\r\n") {
		return ""
	}
	host := strings.ToLower(strings.TrimSuffix(u.Host, ":443"))
	switch host {
	case "ark-acg-cn-beijing.tos-cn-beijing.volces.com",
		"ark-content-generation-cn-beijing.tos-cn-beijing.volces.com",
		"ark-content-generation-ap-southeast-1.tos-ap-southeast-1.volces.com":
	default:
		return ""
	}
	if _, err := url.ParseQuery(u.RawQuery); err != nil {
		return ""
	}
	return raw
}

// VideoLastFrameURL reads the provider result already persisted with the task.
func (t *Task) VideoLastFrameURL() string {
	var result struct {
		Content struct {
			LastFrameURL string `json:"last_frame_url"`
		} `json:"content"`
	}
	if t == nil || common.Unmarshal(t.Data, &result) != nil {
		return ""
	}
	return result.Content.LastFrameURL
}
