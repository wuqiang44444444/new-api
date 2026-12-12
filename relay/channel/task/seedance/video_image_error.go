package seedance

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/QuantumNous/new-api/clienterrlog"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relay/channel/task/seedance/assets"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

const videoImagePrivateKey = "seedance.video_image_private"

// Count requests handed to the HTTP client, after descriptor and TTL checks.
type imageClient struct {
	*http.Client
	creates, queries atomic.Int32
}

func (client *imageClient) Do(req *http.Request) (*http.Response, error) {
	if err := req.Context().Err(); err != nil {
		return nil, err
	}
	if strings.HasSuffix(req.URL.Path, "/CreateAsset") {
		client.creates.Add(1)
	} else {
		client.queries.Add(1)
	}
	return client.Client.Do(req)
}

func FinishVideoImages(c *gin.Context) {
	if _, ok := c.Get(videoImagePrivateKey); !ok {
		return
	}
	c.Set(videoImagePrivateKey, nil)
	if !common.GetContextKeyBool(c, constant.ContextKeyTaskUpstreamStarted) {
		logger.LogInfo(c, "video image preparation outcome=ready_not_submitted")
	}
}

type imageOperationFailure struct {
	operation string
	cause     error
}

func (e *imageOperationFailure) Error() string { return "video image operation failed" }
func (e *imageOperationFailure) Unwrap() error { return e.cause }

// A business rejection stays local to the image stage for retry/ban purposes.
// Its safe code and reason must survive the generic local 403 projection.
type VideoImageRejection struct{ message string }

func (e *VideoImageRejection) Error() string { return e.message }

func videoImageFailure(c *gin.Context, info *relaycommon.RelayInfo, err error, private []string) *dto.TaskError {
	d, _ := assets.UpstreamDiagnosticFields(err)
	var op *imageOperationFailure
	details := map[string]string{"upstream_stage": d.Stage}
	if errors.Is(err, context.DeadlineExceeded) {
		d.Class = assets.AssetClassTimeout
	}
	if errors.Is(err, context.Canceled) {
		d.Class = "cancelled"
	}
	if errors.As(err, &op) {
		details["operation"] = op.operation
	}
	var business *assets.VideoImageError
	var message string
	if errors.As(err, &business) {
		d.StatusCode, d.ProviderCode, d.Class = business.Status, business.Code, assets.AssetClassApplicationError
		details["upstream_stage"] = assets.AssetStageDecodeResponse
		if business.Status/100 != 2 {
			d.Class = assets.AssetClassUpstreamHTTP
		}
		private = append(private, business.ID)
		message = business.Message
	}
	code, message := safeJDVideoError(d.ProviderCode, message, private)
	message = common.PublicTaskErrorMessageForModel(message, info.OriginModelName, info.UpstreamModelName)
	message = strings.Join(strings.Fields(message), " ")
	details["provider_message"] = message
	details["provider_code"] = code
	if d.StatusCode > 0 {
		details["upstream_status"] = strconv.Itoa(d.StatusCode)
	}
	status := d.StatusCode
	var failure *dto.TaskError
	switch {
	case c.Request.Context().Err() != nil || errors.Is(err, context.DeadlineExceeded):
		failure = imageFailure(http.StatusGatewayTimeout, "upstream_unavailable")
	case status == 429 || (status/100 == 2 && code == "429"):
		failure = imageFailure(429, "rate_limit_exceeded")
	case status == 401:
		failure = imageFailure(502, "upstream_auth_error")
	case status == 400 || status == 403 || status == 422 || (status/100 == 2 && business != nil):
		if status/100 == 2 {
			status = 400
		}
		if code == "" {
			code = "upstream_rejected"
		}
		if message == "" {
			message = "Video service rejected the image"
		}
		failure = &dto.TaskError{Code: code, Message: message, StatusCode: status, Error: &VideoImageRejection{message}, LocalError: true, NoRetry: true}
	default:
		failure = imageFailure(502, "upstream_unavailable")
	}
	if d.Class == "" {
		d.Class = assets.AssetClassInvalidResponse
	}
	clienterrlog.Attach(c.Request.Context(), clienterrlog.Report{
		Stage: "video_image_preparation", Reason: d.Class, PublicCode: failure.Code, Detail: details,
		ChannelID: info.ChannelId, Model: info.OriginModelName, Protocol: string(info.ChannelOtherSettings.VideoUpstreamProtocol),
	})
	return failure
}

// Redact exact request-only values before whitespace normalization and length
// limits. Never save identifiers just to support later polling diagnostics.
func safeJDVideoError(code, message string, private []string) (string, string) {
	for _, raw := range private {
		value := strings.TrimSpace(raw)
		if value == "" {
			continue
		}
		if code == value || (len(value) > 3 && strings.Contains(code, value)) {
			code = ""
		}
		message = strings.ReplaceAll(message, "asset://"+raw, "[redacted]")
		message = strings.ReplaceAll(message, "asset://"+value, "[redacted]")
		if len(value) > 3 || strings.ContainsAny(value, " +./-") {
			message = strings.ReplaceAll(message, value, "[redacted]")
		} else {
			message = regexp.MustCompile(`\b`+regexp.QuoteMeta(value)+`\b`).ReplaceAllString(message, "[redacted]")
		}
	}
	if jdCloudIdentity.MatchString(code) || jdCloudPrivateID.MatchString(code) || jdCloudModelName.MatchString(code) {
		code = ""
	}
	return common.PublicTaskErrorCode(code), JDCloudVideoErrorMessage(message)
}

func RedactVideoImageError(c *gin.Context, code, message string) (string, string) {
	if c == nil {
		return safeJDVideoError(code, message, nil)
	}
	values, _ := c.Get(videoImagePrivateKey)
	private, _ := values.([]string)
	return safeJDVideoError(code, message, private)
}
