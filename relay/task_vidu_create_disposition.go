package relay

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

// Both Drama endpoints returned this envelope for missing authentication.
// Their empty 403 and undocumented parameter errors do not establish an outcome.
func viduCreateDisposition(status int, body []byte) relaycommon.TaskCreateDisposition {
	if status != http.StatusUnauthorized {
		return relaycommon.TaskCreateOutcomeUnknown
	}
	var response map[string]any
	if common.Unmarshal(body, &response) != nil || len(response) != 4 ||
		response["code"] != float64(http.StatusUnauthorized) ||
		response["reason"] != "Unauthorized" || response["message"] != "unauthorized" {
		return relaycommon.TaskCreateOutcomeUnknown
	}
	metadata, _ := response["metadata"].(map[string]any)
	traceID, _ := metadata["trace_id"].(string)
	if len(metadata) != 1 || strings.TrimSpace(traceID) == "" {
		return relaycommon.TaskCreateOutcomeUnknown
	}
	return relaycommon.TaskCreateTerminalRejection
}
