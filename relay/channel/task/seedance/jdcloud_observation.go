package seedance

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

var (
	jdCloudLabel     = regexp.MustCompile(`(?i)\b(?:asset[ _-]*id|group[ _-]*id|project(?:[ _-]*name)?|provider|account[ _-]*id|region)\s*["']?\s*[:=]`)
	jdCloudRequestID = regexp.MustCompile(`(?i)\s*request[ _-]*id\s*[:=]\s*[a-z0-9_-]+`)
	jdCloudPrivateID = regexp.MustCompile(`(?i)\b(?:sdan|cgt|asset|group|pk)-[a-z0-9_.-]+\b`)
	jdCloudModelName = regexp.MustCompile(`(?i)\b(?:doubao|dreamina)-seedance(?:[-._][a-z0-9]+)*\b`)
	jdCloudIdentity  = regexp.MustCompile(`(?i)\b(?:jdcloud|jd cloud|modelservice\.jdcloud\.com)\b|京东云`)
)

// JDCloudVideoErrorMessage removes identifiers from business errors whose model
// and request ID may differ from the gateway model mapping and request ID.
func JDCloudVideoErrorMessage(message string) string {
	// Opaque IDs can contain whitespace. Do not try to guess the end of
	// an echoed request-only reference in a submission or polling error.
	if strings.Contains(strings.ToLower(message), "asset://") || jdCloudLabel.MatchString(message) {
		return "Video service rejected a media reference"
	}
	message = jdCloudRequestID.ReplaceAllString(message, "")
	message = jdCloudPrivateID.ReplaceAllString(message, "[redacted]")
	message = jdCloudModelName.ReplaceAllString(message, "requested model")
	return jdCloudIdentity.ReplaceAllString(message, "video service")
}

func normalizeJDCloudObservation(body []byte, task *model.Task) ([]byte, error) {
	var observation map[string]json.RawMessage
	if err := common.Unmarshal(body, &observation); err != nil {
		return nil, &relaycommon.UpstreamContractViolation{Reason: "invalid video task observation"}
	}
	var status string
	if err := common.Unmarshal(observation["status"], &status); err != nil {
		return nil, &relaycommon.UpstreamContractViolation{Reason: "invalid video task status"}
	}
	switch status {
	case "succeeded":
		var content struct {
			VideoURL string `json:"video_url"`
		}
		if err := common.Unmarshal(observation["content"], &content); err != nil || strings.TrimSpace(content.VideoURL) == "" {
			return nil, &relaycommon.UpstreamContractViolation{Reason: "succeeded task has no video result"}
		}
	case "queued", "running", "failed", "cancelled", "expired":
	default:
		return nil, &relaycommon.UpstreamContractViolation{Reason: "unsupported video task status"}
	}
	if raw := observation["error"]; len(raw) != 0 && string(raw) != "null" {
		var detail struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		if status != "failed" || common.Unmarshal(raw, &detail) != nil {
			return nil, &relaycommon.UpstreamContractViolation{Reason: "conflicting video task error"}
		}
		detail.Code, detail.Message = safeJDVideoError(detail.Code, detail.Message, nil)
		var err error
		observation["error"], err = common.Marshal(map[string]string{
			"code":    detail.Code,
			"message": detail.Message,
		})
		if err != nil {
			return nil, err
		}
	}
	// The provider can replace this identifier with its own account value.
	delete(observation, "volcengine_id")
	delete(observation, "safety_identifier")
	delete(observation, "task_id")
	delete(observation, "upstream_id")
	if raw := observation["upstream_task_id"]; common.GetJsonType(raw) != "string" {
		delete(observation, "upstream_task_id")
	}
	// Keep pass-through values as raw JSON. Only error and content need
	// inspection by the shared sanitizer.
	result := make(map[string]any, len(observation))
	for key, raw := range observation {
		if key == "error" || key == "content" {
			var value any
			if err := common.Unmarshal(raw, &value); err != nil {
				return nil, err
			}
			result[key] = value
		} else {
			result[key] = raw
		}
	}
	return sanitizePluginObservationFields(result, dto.VideoUpstreamProtocolJDCloudModelArkV3, task.Properties.OriginModelName, task.Properties.UpstreamModelName)
}
