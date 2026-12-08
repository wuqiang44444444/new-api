package relay

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

func jdCloudSeedanceCreateDisposition(status int, body []byte) relaycommon.TaskCreateDisposition {
	if status != http.StatusBadRequest {
		return relaycommon.TaskCreateOutcomeUnknown
	}
	var envelope map[string]json.RawMessage
	if err := common.Unmarshal(body, &envelope); err != nil || len(envelope) != 1 {
		return relaycommon.TaskCreateOutcomeUnknown
	}
	var rejection map[string]string
	if err := common.Unmarshal(envelope["error"], &rejection); err != nil ||
		strings.TrimSpace(rejection["message"]) == "" ||
		(rejection["type"] != "" && rejection["type"] != "BadRequest") {
		return relaycommon.TaskCreateOutcomeUnknown
	}
	switch rejection["code"] {
	case "InvalidParameter", "InvalidParameter.TaskTypeConstraint":
	default:
		return relaycommon.TaskCreateOutcomeUnknown
	}
	for field := range rejection {
		switch field {
		case "code", "message", "type", "param":
		default:
			return relaycommon.TaskCreateOutcomeUnknown
		}
	}
	return relaycommon.TaskCreateTerminalRejection
}
