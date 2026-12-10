package model

import (
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
)

const TaskVideoResultStatusOfficial = "official_direct"

// OfficialVideoResult returns the original object URL and its signed expiry (zero if unknown).
// Only provider-owned Seedance result buckets documented by Ark / BytePlus qualify.
func (t *Task) OfficialVideoResult(part string) (string, int64) {
	if t == nil || !t.PrivateData.AllowOfficialVideoResult || t.Status != TaskStatusSuccess ||
		t.ClientDeletedAt != 0 || t.ClientProtocol != TaskClientProtocolModelArkV3 ||
		string(t.Platform) != strconv.Itoa(constant.ChannelTypeSeedanceLink) {
		return "", 0
	}
	var raw string
	switch part {
	case TaskVideoResultPartVideo:
		raw = t.PrivateData.ResultURL
	case TaskVideoResultPartLastFrame:
		raw = t.VideoLastFrameURL()
	default:
		return "", 0
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Path == "" || u.Path == "/" ||
		strings.ContainsAny(raw, "\\# \t\r\n") {
		return "", 0
	}
	host := strings.ToLower(strings.TrimSuffix(u.Host, ":443"))
	switch host {
	case "ark-acg-cn-beijing.tos-cn-beijing.volces.com",
		"ark-content-generation-cn-beijing.tos-cn-beijing.volces.com",
		"ark-content-generation-ap-southeast-1.tos-ap-southeast-1.volces.com":
	default:
		return "", 0
	}
	// Use the upstream signing clock when present. Never renew on task reads.
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return "", 0
	}
	var expiry int64
	if query.Has("X-Tos-Date") || query.Has("X-Tos-Expires") {
		issued, err := time.Parse("20060102T150405Z", query.Get("X-Tos-Date"))
		ttl, ttlErr := strconv.ParseInt(query.Get("X-Tos-Expires"), 10, 32)
		if err != nil || ttlErr != nil || ttl <= 0 || len(query["X-Tos-Date"]) != 1 || len(query["X-Tos-Expires"]) != 1 {
			return "", 0
		}
		expiry = issued.Unix() + ttl
	}
	return raw, expiry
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
