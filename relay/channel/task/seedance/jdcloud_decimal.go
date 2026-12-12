package seedance

import (
	"math"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

// JD forwards a distinct decimal-string envelope on VY. Recognize only that
// wire format under the frozen JD protocol, never a model or current channel.
// Ordinary ModelArk usage and identity checks still run on the result.
func normalizeJDCloudDecimalFields(body []byte) ([]byte, error) {
	var fields map[string]common.RawMessage
	if common.Unmarshal(body, &fields) != nil || common.GetJsonType(fields["frames_per_second"]) != "string" || common.GetJsonType(fields["duration"]) != "string" {
		return body, nil
	}
	if _, exists := fields["framespersecond"]; exists {
		return nil, &relaycommon.UpstreamContractViolation{Reason: "ambiguous video frame rate"}
	}
	for _, f := range decimalTaskFields {
		raw, ok := fields[f.wire]
		if !ok || string(raw) == "null" {
			continue
		}
		n, valid := decimalTaskInteger(raw, f.min, f.max)
		if !valid {
			return nil, &relaycommon.UpstreamContractViolation{Reason: "invalid video task " + f.wire}
		}
		delete(fields, f.wire)
		fields[f.canonical] = strconv.AppendInt(nil, n, 10)
	}
	var content map[string]common.RawMessage
	if common.Unmarshal(fields["content"], &content) == nil && string(content["last_frame_url"]) == `""` {
		delete(content, "last_frame_url")
		fields["content"], _ = common.Marshal(content)
	}
	var usage map[string]common.RawMessage
	if common.Unmarshal(fields["usage"], &usage) == nil && usage != nil {
		var completion, total int64
		hasTotal := false
		for _, key := range []string{"completion_tokens", "total_tokens", "prompt_tokens"} {
			raw, exists := usage[key]
			if !exists || string(raw) == "null" {
				continue
			}
			n, ok := decimalTaskInteger(raw, 0, math.MaxInt32)
			if !ok {
				// Keep the video deliverable, but wait for trustworthy usage.
				delete(fields, "usage")
				return common.Marshal(fields)
			}
			usage[key] = strconv.AppendInt(nil, n, 10)
			switch key {
			case "completion_tokens":
				completion = n
			case "total_tokens":
				total, hasTotal = n, true
			}
		}
		if hasTotal && total < completion {
			delete(fields, "usage")
		} else {
			fields["usage"], _ = common.Marshal(usage)
		}
	}
	return common.Marshal(fields)
}
