package model

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
)

// projectLogModelDiagnostics keeps routing identities visible to administrators
// and strips them from all customer reads, including historical log rows.
func projectLogModelDiagnostics(values map[string]json.RawMessage, visibility logOtherVisibility) bool {
	if visibility == logOtherVisibilityUser {
		changed := false
		for _, key := range []string{"upstream_model_name", "is_model_mapped", "response_model"} {
			if _, exists := values[key]; exists {
				delete(values, key)
				changed = true
			}
		}
		return changed
	}

	if len(values["task_id"]) == 0 || len(values["upstream_model_name"]) != 0 {
		return false
	}
	var admin struct {
		UpstreamModel json.RawMessage `json:"upstream_model_name"`
	}
	if common.Unmarshal(values[logOtherAdminInfoKey], &admin) != nil || len(admin.UpstreamModel) == 0 {
		return false
	}
	values["upstream_model_name"] = admin.UpstreamModel
	values["is_model_mapped"] = json.RawMessage("true")
	return true
}
