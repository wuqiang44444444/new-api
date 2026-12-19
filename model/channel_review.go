package model

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const (
	ChannelReviewPending  = "pending"
	ChannelReviewApproved = "approved"
)

// Ordinary channel creates, copies and edits cannot set review facts. Existing
// and manually created channels have no review and retain their normal lifecycle.
type ChannelReview struct {
	ReviewVersion string `json:"review_version,omitempty" gorm:"-"`
	ReviewStatus  string `json:"review_status,omitempty" gorm:"->;size:16;index"`
	ReviewedBy    int    `json:"reviewed_by,omitempty" gorm:"->"`
	ReviewedAt    int64  `json:"reviewed_at,omitempty" gorm:"->;bigint"`
}

// Bind the operator's decision to the displayed configuration, including
// credential rotations. Never put a key on an administrative response object.
func channelReviewVersion(channel Channel, key string) (string, error) {
	channel = ChannelBulkSnapshot(channel)
	channel.Key = key
	channel.ReviewVersion = ""
	data, err := common.Marshal(channel)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, []byte(common.CryptoSecret))
	mac.Write([]byte("channel-review-v1"))
	mac.Write(data)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func AttachChannelReviewVersions(channels []*Channel) error {
	pending := make(map[int]*Channel)
	var ids []int
	for _, ch := range channels {
		if ch.ReviewStatus == ChannelReviewPending {
			pending[ch.Id] = ch
			ids = append(ids, ch.Id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var keys []struct {
		Id  int
		Key string
	}
	if err := DB.Model(&Channel{}).Select("id", "key").Where("id IN ?", ids).Find(&keys).Error; err != nil {
		return err
	}
	for _, row := range keys {
		ch := pending[row.Id]
		version, err := channelReviewVersion(*ch, row.Key)
		if err != nil {
			return err
		}
		ch.ReviewVersion = version
	}
	return nil
}

func (r ChannelReview) ReviewBlocksActivation() bool {
	return r.ReviewStatus != "" && r.ReviewStatus != ChannelReviewApproved
}

var ErrChannelReviewRequired = common.NewMessage("This channel requires approval before it can be enabled or copied.")

func ApproveChannels(ids []int, versions map[int]string, actor int, audit ChannelStatusAudit) error {
	ordered := sortedUniqueChannelIDs(ids)
	if actor <= 0 || len(ids) == 0 || len(ids) > 1000 || len(ordered) != len(ids) {
		return common.NewMessage("Invalid parameters")
	}
	err := DB.Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		now := common.GetTimestamp()
		for _, id := range ordered {
			channel, err := lockChannelForMutation(tx, id)
			if err != nil {
				return err
			}
			if channel.ReviewStatus != ChannelReviewPending || channel.Status != common.ChannelStatusManuallyDisabled {
				return errors.New("channel is no longer pending review")
			}
			version, err := channelReviewVersion(*channel, channel.Key)
			if err != nil || !hmac.Equal([]byte(version), []byte(versions[id])) {
				return errors.New("channel configuration changed during review")
			}
			result := tx.Table("channels").Where("id = ? AND review_status = ?", id, ChannelReviewPending).
				Updates(map[string]any{"review_status": ChannelReviewApproved, "reviewed_by": actor, "reviewed_at": now})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return errors.New("channel review changed")
			}
			if _, _, _, err := updateChannelStatusTx(tx, id, "", common.ChannelStatusEnabled, "manual operation", actor, false); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, id := range ordered {
		recordChannelStatusTransition(id, common.ChannelStatusManuallyDisabled, common.ChannelStatusEnabled, ChannelStatusSourceManualBatch, actor, audit)
	}
	BumpSyncTopic(SyncTopicChannels)
	InitChannelCache()
	return nil
}
