package model

import (
	"errors"
	"reflect"
	"slices"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// One digest per actor and optional idempotency key. No credentials are retained.
type ChannelBulkReceipt struct {
	Digest    string `gorm:"primaryKey;size:64"`
	ExpiresAt int64  `gorm:"index"`
}

type ChannelBulkChange struct {
	Before  *Channel
	After   Channel
	Columns []string
	Status  int
}

var ErrStaleChannelBulk = errors.New("stale channel batch")

func (change *ChannelBulkChange) NeedsAbilityRefresh() bool {
	return change.Before == nil || slices.ContainsFunc(change.Columns, func(field string) bool {
		return field == "models" || field == "group" || field == "priority" || field == "weight" || field == "tag"
	})
}

// Ignore telemetry updated independently of administrative changes.
func ChannelBulkSnapshot(c Channel) Channel {
	c.ResponseTime, c.TestTime, c.BalanceUpdatedTime, c.Balance, c.UsedQuota = 0, 0, 0, 0, 0
	c.Keys, c.BalanceDetail = nil, nil
	c.ChannelInfo.MultiKeyPollingIndex = 0
	return c
}

func ApplyChannelBulk(changes []ChannelBulkChange, digest string, expiresAt int64, actor int, audit ChannelStatusAudit) error {
	// Lock existing rows in a stable order, preserving the request order.
	indices := make([]int, len(changes))
	for i := range indices {
		indices[i] = i
	}
	slices.SortStableFunc(indices, func(i, j int) int { return changes[i].After.Id - changes[j].After.Id })
	// Database errors must never render SQL containing credentials.
	db := DB.Session(&gorm.Session{Logger: logger.Discard})
	err := db.Transaction(func(tx *gorm.DB) error {
		now := common.GetTimestamp()
		if digest != "" {
			if expiresAt <= now {
				return ErrStaleChannelBulk
			}
			if err := tx.Where("expires_at <= ?", now).Delete(&ChannelBulkReceipt{}).Error; err != nil {
				return err
			}
			if err := tx.Create(&ChannelBulkReceipt{Digest: digest, ExpiresAt: expiresAt}).Error; err != nil {
				return err
			}
		}
		for _, i := range indices {
			change := &changes[i]
			next := &change.After
			if change.Before == nil {
				next.CreatedTime = now
				next.Status = common.ChannelStatusManuallyDisabled
				next.ChannelReview = ChannelReview{ReviewStatus: ChannelReviewPending}
				if err := tx.Create(next).Error; err != nil {
					return err
				}
				marked := tx.Table("channels").Where("id = ?", next.Id).Update("review_status", ChannelReviewPending)
				if marked.Error != nil || marked.RowsAffected != 1 {
					return errors.New("failed to mark channel for review")
				}
				if err := next.AddAbilitiesWithActor(tx, actor); err != nil {
					return err
				}
				continue
			}
			current, err := lockChannelForMutation(tx, next.Id)
			if err != nil {
				return err
			}
			if !reflect.DeepEqual(ChannelBulkSnapshot(*current), ChannelBulkSnapshot(*change.Before)) {
				return ErrStaleChannelBulk
			}
			if change.Status != 0 {
				if _, _, _, err := updateChannelStatusTx(tx, next.Id, "", change.Status, "manual batch operation", actor, false); err != nil {
					return err
				}
				continue
			}
			if len(change.Columns) == 0 {
				continue
			}
			if err := tx.Model(current).Select(change.Columns).Updates(next).Error; err != nil {
				return err
			}
			if change.NeedsAbilityRefresh() {
				if err := next.UpdateAbilitiesWithActor(tx, actor); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, change := range changes {
		if change.Status != 0 && change.Before.Status != change.Status {
			recordChannelStatusTransition(change.After.Id, change.Before.Status, change.Status, ChannelStatusSourceManualBatch, actor, audit)
		}
	}
	BumpSyncTopic(SyncTopicChannels)
	InitChannelCache()
	return nil
}
