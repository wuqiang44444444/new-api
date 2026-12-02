package service

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

// CaptureUpstreamUsageCall runs before the SSE scanner can close the body.
// An attempt without a valid response also clears any previous attempt's ID.
func CaptureUpstreamUsageCall(c *gin.Context, req *http.Request, info *relaycommon.RelayInfo, response *http.Response) {
	c.Set(model.UpstreamUsageCallContextKey, model.UpstreamUsageCall{})
	if !info.IsStream || info.ChannelMeta == nil || response == nil || response.StatusCode != http.StatusOK {
		return
	}
	values := response.Header.Values("X-Sub2API-Call-ID")
	if len(values) != 1 || !model.ValidUpstreamUsageCallID(strings.TrimSpace(values[0])) {
		return
	}
	base := model.UpstreamUsageBaseURL(info.ChannelBaseUrl)
	if base == nil || !strings.EqualFold(req.URL.Host, base.Host) || req.URL.Scheme != base.Scheme ||
		(req.Host != "" && !strings.EqualFold(req.Host, base.Host)) ||
		(base.Path != "" && !strings.HasPrefix(req.URL.Path, base.Path+"/")) {
		return
	}
	key := info.ApiKey
	if len(req.Header.Values("Authorization")) > 1 || len(req.Header.Values("X-Api-Key")) > 1 {
		return
	}
	bearer, apiKey := req.Header.Get("Authorization"), req.Header.Get("X-Api-Key")
	if key == "" || (bearer == "" && apiKey == "") ||
		(bearer != "" && bearer != "Bearer "+key) || (apiKey != "" && apiKey != key) {
		return
	}
	c.Set(model.UpstreamUsageCallContextKey, model.UpstreamUsageCall{
		ID: strings.TrimSpace(values[0]), Scope: model.UpstreamUsageCredentialScope(base, key), Version: 2,
	})
}

func appendUpstreamUsageCall(c *gin.Context, other *model.LogOther) {
	value, _ := c.Get(model.UpstreamUsageCallContextKey)
	if call, ok := value.(model.UpstreamUsageCall); ok && call.ID != "" {
		other.SetAdmin("provider_usage_call", call)
	}
}
