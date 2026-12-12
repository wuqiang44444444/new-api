package relay

import (
	"io"
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/clienterrlog"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// Only a verified rejection permits releasing a durable provider POST hold.
func durableTaskHTTPFailure(c *gin.Context, response *http.Response, info *relaycommon.RelayInfo) *dto.TaskError {
	const maxBody = 32 << 10
	var body []byte
	disposition := relaycommon.TaskCreateOutcomeUnknown
	if response.Body != nil {
		var err error
		body, err = io.ReadAll(io.LimitReader(response.Body, maxBody+1))
		if err == nil && len(body) <= maxBody {
			disposition = taskCreateHTTPDisposition(info, response.StatusCode, body)
		} else if len(body) > maxBody {
			body = body[:maxBody]
		}
	}
	relaycommon.SetTaskCreateDisposition(c, disposition)
	if disposition == relaycommon.TaskCreateOutcomeUnknown {
		markAmbiguousTaskCreate(c, info)
	}
	upstream := parseTaskUpstreamHTTPError(c, response.StatusCode, body, info)
	// The final protocol projection may map the public code and HTTP status.
	// Keep the verified rejection's sanitized details separately.
	if disposition == relaycommon.TaskCreateTerminalRejection && info.TaskRelayInfo != nil &&
		info.ClientProtocol == model.TaskClientProtocolModelArkV3 && c != nil && c.Request != nil {
		clienterrlog.Attach(c.Request.Context(), clienterrlog.Report{
			Stage: "video_submission", Reason: "upstream_http",
			ChannelID: info.ChannelId, Model: info.OriginModelName, Protocol: string(info.ChannelOtherSettings.VideoUpstreamProtocol),
			Detail: map[string]string{
				"upstream_status":  strconv.Itoa(response.StatusCode),
				"provider_code":    common.PublicTaskErrorCode(upstream.providerCode),
				"provider_message": upstream.providerMessage,
			},
		})
	}
	if disposition == relaycommon.TaskCreateTerminalRejection && isChannelAlertCredentialRejection(info, upstream) {
		service.MarkChannelAlertCredentialInactive(c, response.StatusCode)
	}
	return taskUpstreamSubmissionError(upstream, info)
}
