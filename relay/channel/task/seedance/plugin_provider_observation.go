package seedance

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// Provider errors are never trusted public text. URL validation is also a host
// boundary; it does not select fields or infer a Provider status.
func validatePluginProviderObservation(body []byte, protocol dto.VideoUpstreamProtocol, originModel, upstreamModel string) ([]byte, error) {
	if protocol == dto.VideoUpstreamProtocolModelArkV3Volcengine || protocol == dto.VideoUpstreamProtocolModelArkV3BytePlus || protocol == dto.VideoUpstreamProtocolModelArkV3CMCC {
		return body, nil
	}
	var result map[string]any
	if err := common.Unmarshal(body, &result); err != nil {
		return nil, err
	}
	return sanitizePluginObservationFields(result, protocol, originModel, upstreamModel)
}

func sanitizePluginObservationFields(result map[string]any, protocol dto.VideoUpstreamProtocol, originModel, upstreamModel string) ([]byte, error) {
	if failure, ok := result["error"].(map[string]any); ok {
		for _, key := range []string{"code", "message"} {
			if value, ok := failure[key].(string); ok {
				failure[key] = common.PublicTaskErrorMessageForModel(value, originModel, upstreamModel)
			}
		}
	}
	if protocol != dto.VideoUpstreamProtocolArkMediaV1 {
		if content, ok := result["content"].(map[string]any); ok {
			for _, key := range []string{"video_url", "last_frame_url"} {
				if raw, exists := content[key]; exists {
					value, ok := raw.(string)
					if !ok {
						return nil, &relaycommon.UpstreamContractViolation{Reason: "invalid video result URL"}
					}
					validated, err := relaycommon.ValidateHTTPSVideoResultURL(value)
					if err != nil {
						return nil, &relaycommon.UpstreamContractViolation{Reason: "invalid video result URL"}
					}
					content[key] = validated
				}
			}
		}
	}
	return common.Marshal(result)
}

// Compatible transports share the strict integer decoder only. Never publish
// a vendor error or settle an ambiguous terminal observation.
func compatibleObservation(body []byte, customer string) ([]byte, error) {
	var root map[string]any
	if err := common.Unmarshal(body, &root); err != nil {
		return nil, err
	}
	invalid := &relaycommon.UpstreamContractViolation{Reason: "unconfirmed compatible video task observation"}
	content, _ := root["content"].(map[string]any)
	video, _ := content["video_url"].(string)
	if root["data"] != nil || root["result"] != nil || root["task_id"] != nil || root["status"] != "succeeded" && (content["video_url"] != nil || content["last_frame_url"] != nil) {
		return nil, invalid
	}
	safe := map[string]any{"id": root["id"], "model": customer, "status": root["status"]}
	// Preserve the public scalar fields, including explicit zero and false.
	// Keep their JSON representation to avoid rounding large seeds.
	var raw map[string]json.RawMessage
	if common.Unmarshal(body, &raw) != nil {
		return nil, invalid
	}
	for _, key := range []string{"seed", "created_at", "updated_at", "duration", "framespersecond", "frames", "priority"} {
		if v, ok := raw[key]; ok {
			var n int64
			if string(v) != "null" && common.Unmarshal(v, &n) == nil && (key != "priority" || n >= 0 && n <= 9) {
				safe[key] = v
			}
		}
	}
	for _, key := range []string{"generate_audio", "draft", "watermark", "camera_fixed", "return_last_frame"} {
		if v, ok := root[key].(bool); ok {
			safe[key] = v
		}
	}
	switch root["resolution"] {
	case "480p", "720p", "1080p", "4K":
		safe["resolution"] = root["resolution"]
	case "4k":
		safe["resolution"] = "4K"
	}
	switch root["ratio"] {
	case "16:9", "4:3", "1:1", "3:4", "9:16", "21:9", "adaptive":
		safe["ratio"] = root["ratio"]
	}
	switch root["status"] {
	case "succeeded":
		if video == "" || root["error"] != nil {
			return nil, invalid
		}
		media := map[string]any{"video_url": video}
		if frame := content["last_frame_url"]; frame != nil {
			media["last_frame_url"] = frame
		}
		safe["content"] = media
		// These three entries have already been reconstructed from integer wire values by normalizeOfficialTaskUsage.
		for _, key := range []string{"usage", "usage_source", "usage_evidence"} {
			if v := root[key]; v != nil {
				safe[key] = v
			}
		}
	case "failed":
		if video != "" {
			return nil, invalid
		}
		safe["error"] = map[string]any{"code": "upstream_error", "message": "video task failed"}
	case "queued", "running":
		if root["error"] != nil || video != "" {
			return nil, invalid
		}
	default:
		return nil, invalid
	}
	return sanitizePluginObservationFields(safe, dto.VideoUpstreamProtocolModelArkV3Compatible, customer, "")
}
