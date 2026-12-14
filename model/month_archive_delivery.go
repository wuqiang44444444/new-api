package model

import (
	"context"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Index only durable events in SQLite. The identity is derived from the
// verified payload; neither this index nor a receipt can authorize a refund.
func archiveTaskKey(request string) *string {
	if strings.HasPrefix(request, taskBillingDeliveryRequestPrefix) {
		return &request
	}
	return nil
}

func archiveDeliveryMatches(task *Task, e TaskBillingDelivery, l Log) bool {
	if task == nil || task.UserId <= 0 || e.DeliveredAt <= 0 || e.SuppressLog || e.CompletionTokens < 0 ||
		!matchesBillingDelivery(task, e, l) {
		return false
	}
	modelName := task.Properties.OriginModelName
	if bc := task.PrivateData.BillingContext; bc != nil && bc.OriginModelName != "" {
		modelName = bc.OriginModelName
	}
	if l.ModelName != modelName {
		return false
	}
	var meta struct {
		Task  string `json:"task_id"`
		Event string `json:"task_billing_event"`
	}
	if l.Other != "" && common.UnmarshalJsonStr(l.Other, &meta) != nil {
		return false
	}
	event := e.Event
	prompt, completion := 0, e.CompletionTokens
	switch e.Event {
	case "create", "refund", "customer_refund":
		completion = 0
	case "complete":
		event = "create" // Image completion is the only public consumption event.
		if image := task.PrivateData.ImageTask; image != nil && image.Usage != nil {
			prompt, completion = image.Usage.PromptTokens, image.Usage.CompletionTokens
			if l.PromptTokens == 0 && l.CompletionTokens == 0 && task.settledPerImage() {
				prompt, completion = 0, 0
			}
		}
	}
	return (meta.Task == "" || meta.Task == task.TaskID) && (meta.Event == "" || meta.Event == event) && l.PromptTokens == prompt && l.CompletionTokens == completion
}

// Compare all rounds of this month against immutable acknowledged events.
// Before detachment the parent must still contain exactly the current round.
// After detachment an unrelated late event belongs to the replacement leaf.
func verifyArchiveDeliveries(ctx context.Context, pg *gorm.DB, path string, r monthArchiveRoute) error {
	cold, closeDB, err := openMonthArchive(path, false)
	if err != nil {
		return err
	}
	defer closeDB()
	cold = cold.WithContext(ctx)
	end, err := archiveWindow(r.Month, r.Dataset)
	if err != nil {
		return err
	}
	var indexed, matched int64
	hasKeys := cold.Migrator().HasColumn(&archiveEntry{}, "TaskEvent")
	if hasKeys {
		if err := cold.Model(&archiveEntry{}).Where("month=? AND task_event IS NOT NULL", r.Month).Count(&indexed).Error; err != nil {
			return err
		}
	}
	const limit = 100
	for cursor := int64(0); ; {
		var events []TaskBillingDelivery
		var tasks []Task
		var online []Log
		keys := make([]string, 0, limit)
		err := executeDailyReportBatch(ctx, func(batch context.Context) error {
			db := pg.WithContext(batch)
			if err := db.Where("created_at>=? AND created_at<? AND id>?", r.Month, end, cursor).Order("id").Limit(limit).Find(&events).Error; err != nil || len(events) == 0 {
				return err
			}
			ids := make([]int64, 0, len(events))
			for _, e := range events {
				if e.TaskRowID <= 0 || e.SuppressLog || e.DeliveredAt <= 0 || !hasKeys {
					return errArchiveIntegrity
				}
				keys = append(keys, fmt.Sprintf("%s%d:%s", taskBillingDeliveryRequestPrefix, e.TaskRowID, e.Event))
				ids = append(ids, e.TaskRowID)
			}
			if err := db.Select("id", "user_id", "app_id", "channel_id", "private_data", "properties", "task_id").Where("id IN ?", ids).Find(&tasks).Error; err != nil {
				return err
			}
			return db.Select("id", "request_id", "created_at", "user_id", "token_id", "channel_id", "quota", "type", "prompt_tokens", "completion_tokens", "model_name", "other").Where("request_id IN ?", keys).Limit(len(keys) + 1).Find(&online).Error
		})
		if err != nil {
			return err
		}
		if len(events) == 0 {
			break
		}
		var entries []archiveEntry
		if err := cold.Where("month=? AND task_event IN ?", r.Month, keys).Limit(len(keys) + 1).Find(&entries).Error; err != nil {
			return err
		}
		byTask := map[int64]*Task{}
		for i := range tasks {
			byTask[tasks[i].ID] = &tasks[i]
		}
		live := map[string]Log{}
		for _, l := range online {
			if _, ok := live[l.RequestId]; ok {
				return errArchiveIntegrity
			}
			live[l.RequestId] = l
		}
		archived := map[string]archiveEntry{}
		for _, entry := range entries {
			if entry.TaskEvent == nil || entry.Kind != "log" {
				return errArchiveIntegrity
			}
			archived[*entry.TaskEvent] = entry
		}
		for i, e := range events {
			key := keys[i]
			entry, found := archived[key]
			l, exists := live[key]
			if !found && r.State == "detached" && exists && archiveDeliveryMatches(byTask[e.TaskRowID], e, l) {
				// The replacement leaf is authoritative even for same-second arrivals.
				continue
			}
			var frozen Log
			if !found || common.Unmarshal(entry.Payload, &frozen) != nil || frozen.RequestId != key || !archiveDeliveryMatches(byTask[e.TaskRowID], e, frozen) {
				return errArchiveIntegrity
			}
			if (entry.Dataset == r.Dataset && r.State == "copying") != exists || (exists && (int64(l.Id) != entry.SourceID || l.CreatedAt != e.CreatedAt)) {
				return errArchiveIntegrity
			}
			matched++
		}
		cursor = events[len(events)-1].ID
		if len(events) < limit {
			break
		}
	}
	if indexed != matched {
		return errArchiveIntegrity
	}
	return nil
}
