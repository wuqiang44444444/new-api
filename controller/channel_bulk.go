package controller

import (
	"encoding/hex"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
)

type bulkItem map[string]common.RawMessage

type bulkResult struct {
	modelSource  string
	ReviewStatus string `json:"review_status,omitempty"`
	Index        int    `json:"index"`
	ID           int    `json:"id"`
	Action       string `json:"action"`
	Name         string `json:"name,omitempty"`
	Error        string `json:"error,omitempty"`
}

func bulkPermission(c *gin.Context, p authz.Permission) bool {
	if c.GetBool("use_access_token") && !service.AccessTokenScopeGranted(c.GetStringSlice("access_token_scopes"), service.AccessTokenScopeOf(p)) {
		return false
	}
	return authz.Can(c.GetInt("id"), c.GetInt("role"), p)
}

// Reject unknown envelope fields before processing any operations.
func bulkBody(c *gin.Context, allowed ...string) bulkItem {
	var data bulkItem
	if common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, 8<<20), &data) != nil {
		return nil
	}
	for key, raw := range data {
		if !slices.Contains(allowed, key) || string(raw) == "null" {
			return nil
		}
	}
	return data
}

func bulkFailure(c *gin.Context, code string) {
	c.JSON(http.StatusOK, gin.H{"success": false, "error": code})
}

func prepareBulkItem(c *gin.Context, item bulkItem, change *model.ChannelBulkChange, result *bulkResult, seen map[int]bool) string {
	var typ int
	for field, target := range map[string]any{"action": &result.Action, "id": &result.ID, "type": &typ, "model_source": &result.modelSource} {
		if raw, ok := item[field]; ok {
			if string(raw) == "null" || common.Unmarshal(raw, target) != nil {
				return field
			}
			delete(item, field)
		}
	}
	source := result.modelSource
	if source != "" && source != "auto" && source != "manual" {
		return "model_source"
	}
	if source == "auto" && item["models"] != nil || source == "manual" && item["models"] == nil {
		return "models"
	}
	switch result.Action {
	case "create":
		if result.ID != 0 {
			return "id"
		}
		result.ReviewStatus = model.ChannelReviewPending
		change.After = model.Channel{Type: typ, Status: common.ChannelStatusManuallyDisabled, AutoBan: common.GetPointer(1), Group: "default"}
		if errField := bulkRequestSettings(c, change, item); errField != "" {
			return errField
		}
	case "update", "enable", "disable":
		if result.ID <= 0 {
			return "id"
		}
		if seen[result.ID] {
			return "duplicate"
		}
		seen[result.ID] = true
		status := result.Action != "update"
		if !bulkPermission(c, authz.ChannelRead) || (status || source == "auto") && !bulkPermission(c, authz.ChannelOperate) || !status && !bulkPermission(c, authz.ChannelWrite) {
			return "permission"
		}
		old, err := model.GetChannelById(result.ID, true)
		if err != nil {
			return "id"
		}
		if !bulkChannelType(old.Type) || old.ChannelInfo.IsMultiKey || typ != 0 && typ != old.Type {
			return "type"
		}
		change.Before, change.After = old, *old
		if result.Action == "enable" && old.ReviewBlocksActivation() {
			return "review_required"
		}
		if status {
			if len(item) != 0 || source != "" {
				return "format"
			}
			change.Status = common.ChannelStatusEnabled
			if result.Action == "disable" {
				change.Status = common.ChannelStatusManuallyDisabled
			}
			change.After.Status = change.Status
			return ""
		}
		if len(item) == 0 && source != "auto" {
			return "format"
		}
	default:
		return "action"
	}
	if source == "auto" && change.After.Type == constant.ChannelTypeAzure {
		return "manual"
	}
	return mergeBulkFields(change, item, source == "auto")
}

// Discover models before starting the write transaction. Each worker owns
// its item's result and uses the channel's configured proxy.
func discoverBulkModels(c *gin.Context, indices []int, changes []model.ChannelBulkChange, results []bulkResult) {
	var wg sync.WaitGroup
	jobs := make(chan int)
	for range min(5, len(indices)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				if c.Request.Context().Err() != nil {
					results[i].Error = "cancelled"
					continue
				}
				ch := changes[i].After
				ids, err := fetchChannelUpstreamModelIDs(&ch)
				if err != nil || len(ids) == 0 || len(ids) > 2000 || slices.ContainsFunc(ids, func(id string) bool {
					return len(id) > 255 || strings.ContainsAny(id, ",\r\n\x00") || strings.Contains(id, ch.Key)
				}) {
					results[i].Error = "fetch"
					continue
				}
				models, err := common.Marshal(ids)
				if err != nil {
					results[i].Error = "models"
					continue
				}
				results[i].Error = mergeBulkFields(&changes[i], bulkItem{"models": models}, false)
			}
		}()
	}
	for _, i := range indices {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
}

func ApplyChannelBulk(c *gin.Context) {
	body := bulkBody(c, "items")
	var items []bulkItem
	if common.Unmarshal(body["items"], &items) != nil || len(items) == 0 || len(items) > 1000 {
		bulkFailure(c, "format")
		return
	}
	actor := c.GetInt("id")
	changes := make([]model.ChannelBulkChange, len(items))
	results := make([]bulkResult, len(items))
	seen := map[int]bool{}
	var auto []int
	valid := true
	for i, item := range items {
		result := &results[i]
		result.Index = i
		result.Error = prepareBulkItem(c, item, &changes[i], result, seen)
		if result.Error != "" {
			valid = false
			continue
		}
		result.Name = changes[i].After.Name
		if result.modelSource == "auto" {
			auto = append(auto, i)
		}
	}
	if valid && len(auto) > 0 {
		discoverBulkModels(c, auto, changes, results)
		for _, i := range auto {
			if results[i].Error != "" {
				valid = false
				break
			}
		}
	}
	if !valid {
		c.JSON(http.StatusOK, gin.H{"success": false, "error": "invalid", "results": results})
		return
	}
	total := 0
	for _, change := range changes {
		if change.NeedsAbilityRefresh() {
			total += len(change.After.GetModels()) * len(change.After.GetGroups())
			if total > 200000 {
				bulkFailure(c, "limit")
				return
			}
		}
	}
	if c.Request.Context().Err() != nil {
		bulkFailure(c, "cancelled")
		return
	}
	var digest string
	if key := strings.TrimSpace(c.GetHeader("Idempotency-Key")); key != "" {
		// Retries can reach another instance or outlive a process restart.
		digest = hex.EncodeToString(common.Sha256Raw([]byte("channel-bulk:" + strconv.Itoa(actor) + ":" + key)))
	}
	if err := model.ApplyChannelBulk(changes, digest, common.GetTimestamp()+900, actor, service.ChannelStatusAuditForRequest(c, nil)); err != nil {
		bulkFailure(c, "commit")
		return
	}
	var disabled, ids []int
	counts := map[string]int{}
	for i, change := range changes {
		id := change.After.Id
		results[i].ID = id
		ids = append(ids, id)
		counts[results[i].Action]++
		if change.Status == common.ChannelStatusManuallyDisabled {
			disabled = append(disabled, id)
		}
	}
	if len(disabled) > 0 {
		closeActiveChannelWebSockets(disabled)
	}
	recordManageAudit(c, "channel.bulk", map[string]any{"ids": ids, "count": len(ids), "operations": counts})
	c.JSON(http.StatusOK, gin.H{"success": true, "results": results})
}
