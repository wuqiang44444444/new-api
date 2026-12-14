package model

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// Inspect deliveries even if no corresponding log exists. A receipt is not
// proof of the debit, and acknowledged but suppressed events still need review.
func (c *billingDayComparison) checkDeliveries(ctx context.Context, tx *gorm.DB, end int64) error {
	const batch = 100
	for cursor := int64(0); ; {
		if err := usageReportBeforeBatch(ctx); err != nil {
			return err
		}
		var events []TaskBillingDelivery
		var tasks []Task
		var logs []Log
		keys := make([]string, 0, batch)
		err := executeDailyReportBatch(ctx, func(ctx context.Context) error {
			ctx, cancel := context.WithTimeout(ctx, dailyReportBatchTimeout(ctx))
			defer cancel()
			db := tx.WithContext(ctx)
			if err := db.Where("created_at >= ? AND created_at < ? AND id > ?", c.Start, end, cursor).Order("id").Limit(batch).Find(&events).Error; err != nil || len(events) == 0 {
				return err
			}
			ids := make([]int64, 0, len(events))
			for _, e := range events {
				ids = append(ids, e.TaskRowID)
				keys = append(keys, fmt.Sprintf("task-billing:%d:%s", e.TaskRowID, e.Event))
			}
			if err := db.Select("id", "user_id", "app_id", "channel_id", "private_data", "finish_time").Where("id IN ?", ids).Find(&tasks).Error; err != nil {
				return err
			}
			// A duplicate outside this day is just as significant as one inside it.
			return db.Select("request_id", "user_id", "token_id", "channel_id", "type", "created_at", "quota").Where("request_id IN ?", keys).Limit(2*batch + 1).Find(&logs).Error
		})
		if err != nil || len(events) == 0 {
			return err
		}
		if len(logs) > 2*batch {
			c.Incomplete = true
		}
		byTask := make(map[int64]*Task, len(tasks))
		for i := range tasks {
			byTask[tasks[i].ID] = &tasks[i]
		}
		byKey := make(map[string][]Log, len(keys))
		for _, l := range logs {
			byKey[l.RequestId] = append(byKey[l.RequestId], l)
		}
		for i, e := range events {
			task := byTask[e.TaskRowID]
			if task == nil || task.UserId <= 0 {
				c.Incomplete = true
				continue
			}
			scope := c.scope(task.UserId)
			found := byKey[keys[i]]
			for _, l := range found {
				if l.UserId != task.UserId {
					c.ConflictingOwners = true
				}
			}
			// A receipt without any log may coexist with a partial projection.
			// All other gaps, including duplicates and conflicts, remain blocking.
			if c.restoring && len(found) == 0 && e.DeliveredAt > 0 && !e.SuppressLog && e.BeforeQuota >= 0 && e.AfterQuota >= 0 {
				if c.missingDeliveryDays == nil {
					c.missingDeliveryDays = make(map[int64]bool)
					c.missingDeliveryUsers = make(map[int]bool)
				}
				c.missingDeliveryUsers[task.UserId] = true
				c.missingDeliveryDays[c.Start] = true
				if e.AfterQuota < e.BeforeQuota && task.FinishTime > 0 {
					at := time.Unix(task.FinishTime, 0).In(UsageAnalyticsZone())
					c.missingDeliveryDays[time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, at.Location()).Unix()] = true
				}
				continue
			}
			if e.SuppressLog || e.DeliveredAt == 0 || len(found) != 1 || !matchesBillingDelivery(task, e, found[0]) {
				scope.DeliveryGaps++
			}
		}
		if len(events) < batch {
			return nil
		}
		cursor = events[len(events)-1].ID
	}
}

func matchesBillingDelivery(task *Task, e TaskBillingDelivery, l Log) bool {
	if e.BeforeQuota < 0 || e.AfterQuota < 0 || l.Quota < 0 || l.UserId != task.UserId || l.ChannelId != task.ChannelId || l.TokenId != task.PrivateData.TokenId ||
		(task.AppID != 0 && task.AppID != l.TokenId) || l.CreatedAt != e.CreatedAt {
		return false
	}
	switch e.Event {
	case "complete":
		return l.Type == LogTypeConsume && l.Quota == e.AfterQuota
	case "create":
		return e.BeforeQuota == 0 && l.Type == LogTypeConsume && l.Quota == e.AfterQuota
	case "refund", "customer_refund":
		return l.Type == LogTypeRefund && l.Quota == e.BeforeQuota-e.AfterQuota
	case "adjustment":
		if e.AfterQuota < e.BeforeQuota {
			return l.Type == LogTypeRefund && l.Quota == e.BeforeQuota-e.AfterQuota
		}
		return l.Type == LogTypeConsume && l.Quota == e.AfterQuota-e.BeforeQuota
	default:
		return false
	}
}
