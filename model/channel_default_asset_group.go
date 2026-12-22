package model

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

type ChannelDefaultAssetGroup struct {
	ChannelID       int    `json:"-" gorm:"primaryKey;autoIncrement:false"`
	ProviderGroupID string `json:"-" gorm:"type:text;not null"`
}

func getChannelDefaultAssetGroup(tx *gorm.DB, channelID int) (*ChannelDefaultAssetGroup, error) {
	var record ChannelDefaultAssetGroup
	result := tx.Session(&gorm.Session{Logger: tx.Logger.LogMode(gormlogger.Silent)}).
		Where("channel_id = ?", channelID).Limit(1).Find(&record)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, nil
	}
	return &record, nil
}

var ErrDefaultAssetGroupBusy = errors.New("default asset group is already being configured")
var localAssetGroupLocks sync.Map

// ConfigureDefaultAssetGroup serializes explicit administrative operations only.
// Server databases use session locks across instances. There is no transaction
// or row lock during provider I/O, and a competing click never queues a retry.
func (channel *Channel) ConfigureDefaultAssetGroup(ctx context.Context, create func() (string, error)) error {
	if channel.Id <= 0 {
		return errors.New("invalid channel")
	}
	if _, busy := localAssetGroupLocks.LoadOrStore(channel.Id, struct{}{}); busy {
		return ErrDefaultAssetGroupBusy
	}
	defer localAssetGroupLocks.Delete(channel.Id)
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		return channel.configureDefaultAssetGroup(DB.WithContext(ctx), create)
	}
	return DB.WithContext(ctx).Connection(func(conn *gorm.DB) error {
		lockSQL, unlockSQL := "SELECT GET_LOCK(?, 0)", "SELECT RELEASE_LOCK(?)"
		args := []any{fmt.Sprintf("new-api:asset-group:%d", channel.Id)}
		if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
			lockSQL, unlockSQL = "SELECT pg_try_advisory_lock(?, ?)", "SELECT pg_advisory_unlock(?, ?)"
			args = []any{int32(0x41677270), channel.Id}
		}
		session := conn.WithContext(context.WithoutCancel(ctx))
		var locked bool
		if err := session.Raw(lockSQL, args...).Row().Scan(&locked); err != nil {
			return err
		}
		if !locked {
			return ErrDefaultAssetGroupBusy
		}
		defer session.Exec(unlockSQL, args...)
		return channel.configureDefaultAssetGroup(conn, create)
	})
}

func (channel *Channel) configureDefaultAssetGroup(db *gorm.DB, create func() (string, error)) error {
	existing, err := channel.defaultAssetGroup(db)
	if err != nil || existing != nil {
		return err
	}
	id, err := create()
	if err != nil {
		return err
	}
	if strings.TrimSpace(id) == "" {
		return errors.New("empty default asset group")
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := channel.lockAssetGroupTenant(tx); err != nil {
			return err
		}
		if err := channel.checkDefaultGroupOwnership(tx, id); err != nil {
			return err
		}
		record := ChannelDefaultAssetGroup{ChannelID: channel.Id, ProviderGroupID: id}
		return tx.Session(&gorm.Session{Logger: tx.Logger.LogMode(gormlogger.Silent)}).Create(&record).Error
	})
}

func deleteChannelDefaultAssetGroupsTx(tx *gorm.DB, channelIDs []int) error {
	if len(channelIDs) == 0 || !tx.Migrator().HasTable(&ChannelDefaultAssetGroup{}) {
		return nil
	}
	return tx.Session(&gorm.Session{Logger: tx.Logger.LogMode(gormlogger.Silent)}).
		Where("channel_id IN ?", channelIDs).Delete(&ChannelDefaultAssetGroup{}).Error
}

func (channel *Channel) lockAssetGroupTenant(tx *gorm.DB) error {
	current, err := lockChannelForMutation(tx, channel.Id)
	if err != nil {
		return err
	}
	changes, err := ChannelAssetTenantBoundaryChanges(channel, current)
	if err != nil {
		return err
	}
	if channel.Type != current.Type || len(changes) != 0 || strings.TrimSpace(channel.Key) != strings.TrimSpace(current.Key) {
		return errors.New("asset tenant changed during default group operation")
	}
	return nil
}

// DefaultAssetGroup reads only the group belonging to the selected connection.
// Release the channel lock before any remote request.
func (channel *Channel) DefaultAssetGroup(ctx context.Context) (*ChannelDefaultAssetGroup, error) {
	return channel.defaultAssetGroup(DB.WithContext(ctx))
}

func (channel *Channel) defaultAssetGroup(db *gorm.DB) (*ChannelDefaultAssetGroup, error) {
	var record *ChannelDefaultAssetGroup
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := channel.lockAssetGroupTenant(tx); err != nil {
			return err
		}
		var err error
		record, err = getChannelDefaultAssetGroup(tx, channel.Id)
		return err
	})
	return record, err
}
