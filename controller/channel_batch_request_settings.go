package controller

import (
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"golang.org/x/net/http/httpguts"
)

// BatchSetChannelRequestSettings applies one sparse patch to the selection.
// Never accept whole setting documents or copy settings between channels.
func BatchSetChannelRequestSettings(c *gin.Context) {
	if !bulkPermission(c, authz.ChannelRead) || !bulkPermission(c, authz.ChannelWrite) {
		bulkFailure(c, "permission")
		return
	}
	body := bulkBody(c, "ids", "fields")
	var ids []int
	var fields bulkItem
	if common.Unmarshal(body["ids"], &ids) != nil || len(ids) == 0 || len(ids) > 1000 {
		bulkFailure(c, "ids")
		return
	}
	// Keep expanded edits within the same byte budget as a bulk item list.
	if len(body["fields"]) > (8<<20)/len(ids) {
		bulkFailure(c, "limit")
		return
	}
	if common.Unmarshal(body["fields"], &fields) != nil || len(fields) == 0 {
		bulkFailure(c, "fields")
		return
	}
	codes, hasCodes := fields["status_code_mapping"]
	if hasCodes && !validBulkStatusCodes(string(codes)) {
		bulkFailure(c, "status_code_mapping")
		return
	}
	delete(fields, "status_code_mapping")
	seen := map[int]bool{}
	changes := make([]model.ChannelBulkChange, 0, len(ids))
	for _, id := range ids {
		if id <= 0 || seen[id] {
			bulkFailure(c, "ids")
			return
		}
		seen[id] = true
		ch, err := model.GetChannelById(id, true)
		if err != nil {
			bulkFailure(c, "ids")
			return
		}
		if ch.Type == constant.ChannelTypeSeedanceLink || ch.Type == constant.ChannelTypeMiniMaxLink {
			bulkFailure(c, "type")
			return
		}
		if ch.Type == constant.ChannelTypeTaskPlugin && !bulkPermission(c, authz.TaskPluginBind) {
			bulkFailure(c, "permission")
			return
		}
		change := model.ChannelBulkChange{Before: ch, After: *ch}
		if hasCodes {
			change.After.StatusCodeMapping = common.GetPointer(bulkOverrideText(codes))
			change.Columns = append(change.Columns, "status_code_mapping")
		}
		patch := maps.Clone(fields)
		if field := bulkRequestSettings(c, &change, patch); field != "" {
			bulkFailure(c, field)
			return
		}
		if len(patch) > 0 {
			bulkFailure(c, "fields")
			return
		}
		// The single-channel editor can normalize unrelated plugin configuration.
		// Keep the raw merged settings and only take filter normalization back.
		validated := change.After
		if err := validateChannel(&validated, false); err != nil {
			bulkFailure(c, "setting")
			return
		}
		if fields["upstream_response_header_filters"] != nil || fields["response_usage_filters"] != nil {
			change.After.Setting = validated.Setting
		}
		changes = append(changes, change)
	}
	if c.Request.Context().Err() != nil || model.ApplyChannelBulk(changes, "", 0, c.GetInt("id"), model.ChannelStatusAudit{}) != nil {
		bulkFailure(c, "commit")
		return
	}
	names := slices.Sorted(maps.Keys(fields))
	if hasCodes {
		names = append(names, "status_code_mapping")
	}
	recordManageAudit(c, "channel.batch.request_settings", map[string]any{"ids": ids, "fields": names})
	c.JSON(http.StatusOK, gin.H{"success": true, "count": len(ids)})
}

// Parameter operations can also edit headers. Apply the same credential
// restrictions as the header editor to explicit sources and destinations.
func validBatchHeaderOperations(raw common.RawMessage) bool {
	var rules struct {
		Operations []struct {
			Mode, Path, From, To string
			Value                common.RawMessage
		}
	}
	if common.Unmarshal(raw, &rules) != nil {
		return false
	}
	for _, op := range rules.Operations {
		switch strings.ToLower(strings.TrimSpace(op.Mode)) {
		case "set_header":
			header, err := common.Marshal(bulkItem{strings.TrimSpace(op.Path): op.Value})
			if err != nil || !validBulkHeaderOverride(header) {
				return false
			}
		case "copy_header", "move_header":
			if bulkCredentialHeader(op.Path) || bulkCredentialHeader(op.From) || bulkCredentialHeader(op.To) {
				return false
			}
		case "sync_fields":
			for _, target := range []string{op.From, op.To} {
				kind, name, _ := strings.Cut(target, ":")
				if strings.EqualFold(strings.TrimSpace(kind), "header") && bulkCredentialHeader(name) {
					return false
				}
			}
		case "pass_headers":
			var names []string
			if common.Unmarshal(op.Value, &names) != nil {
				var list string
				if common.Unmarshal(op.Value, &list) != nil {
					return false
				}
				names = strings.Split(list, ",")
			}
			for _, name := range names {
				if !httpguts.ValidHeaderFieldName(strings.TrimSpace(name)) || bulkCredentialHeader(name) {
					return false
				}
			}
		}
	}
	return true
}
