package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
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

func (channel *Channel) WithDefaultGroupLock(ctx context.Context, run func(*gorm.DB) error) error {
	if channel.Id <= 0 {
		return errors.New("invalid channel")
	}
	return withDefaultGroupLock(ctx, DB, fmt.Sprintf("channel:%d", channel.Id), run)
}

// The destination lock covers the read and dispatch decision. The durable
// claim still protects an unconfirmed POST after the connection is released.
func WithDefaultGroupTargetLock(ctx context.Context, db *gorm.DB, target string, run func(*gorm.DB) error) error {
	return withDefaultGroupLock(ctx, db, "target:"+target, run)
}

func withDefaultGroupLock(ctx context.Context, db *gorm.DB, key string, run func(*gorm.DB) error) error {
	if _, busy := localAssetGroupLocks.LoadOrStore(key, struct{}{}); busy {
		return ErrDefaultAssetGroupBusy
	}
	defer localAssetGroupLocks.Delete(key)
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		return run(db.WithContext(ctx))
	}
	lockedRun := func(conn *gorm.DB) error {
		lockSQL, unlockSQL := "SELECT GET_LOCK(?, 0)", "SELECT RELEASE_LOCK(?)"
		// MySQL limits named locks to 64 characters.
		args := []any{SeedanceDigest("default-group", key)}
		channelID, err := strconv.Atoi(strings.TrimPrefix(key, "channel:"))
		if err == nil {
			args = []any{fmt.Sprintf("new-api:asset-group:%d", channelID)}
		}
		if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
			lockSQL, unlockSQL = "SELECT pg_try_advisory_lock(?, hashtext(?))", "SELECT pg_advisory_unlock(?, hashtext(?))"
			args = []any{int32(0x41677271), key}
			if err == nil {
				lockSQL, unlockSQL = "SELECT pg_try_advisory_lock(?, ?)", "SELECT pg_advisory_unlock(?, ?)"
				args = []any{int32(0x41677270), channelID}
			}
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
		return run(conn)
	}
	if _, pinned := db.Statement.ConnPool.(*sql.Conn); !pinned {
		return db.WithContext(ctx).Connection(lockedRun)
	}
	return lockedRun(db)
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
