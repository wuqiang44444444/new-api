package service

import (
	"github.com/QuantumNous/new-api/clienterrlog"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

// AttachModelArkVideoError fills missing diagnostics at both ModelArk exits.
// Only registered public codes are safe as reasons. More specific reports
// from validation, billing and provider adapters win field by field.
func AttachModelArkVideoError(c *gin.Context, code string) {
	if c.Request == nil {
		return
	}
	var stage string
	switch code {
	case "invalid_request", "unsupported_parameter", "invalid_video_parameter", "invalid_video_contract", "invalid_draft_task":
		stage = "request_validation"
	case "model_not_allowed", "permission_denied", "authentication_error":
		stage = "access_control"
	case "model_not_found", "seedance_plugin_unavailable", "minimax_plugin_unavailable":
		stage = "channel_selection"
	case "insufficient_quota":
		stage = "billing_preconsume"
	case "model_price_error":
		stage = "pricing"
	case "rate_limit_exceeded":
		stage = "rate_limit"
	case "hosted_media_unavailable", "reference_audio_unavailable":
		stage = "media_preparation"
	case "upstream_unavailable", "upstream_auth_error", "upstream_rejected", "conflict", "internal_error", "request_cancelled":
		stage = "video_request"
	case "task_not_found":
		// Missing and inaccessible tasks must remain indistinguishable.
		stage = "task_lookup"
	default:
		// A provider business code can be public without being a reason label.
		clienterrlog.Attach(c.Request.Context(), clienterrlog.Report{PublicCode: common.PublicTaskErrorCode(code)})
		return
	}
	clienterrlog.Attach(c.Request.Context(), clienterrlog.Report{
		Stage: stage, Reason: code, PublicCode: code, Protocol: model.TaskClientProtocolModelArkV3,
	})
}
