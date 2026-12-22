package model

import (
	"context"
	"errors"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChannelDefaultAssetGroupReuseAndChannelDelete(t *testing.T) {
	db := withSeedanceChannelDB(t)
	channel := seedanceTestChannel("seedance-default-group", common.ChannelStatusEnabled)
	require.NoError(t, db.Create(channel).Error)

	require.NoError(t, channel.ConfigureDefaultAssetGroup(t.Context(), func() (string, error) {
		return "provider-group-one", nil
	}))
	require.NoError(t, channel.ConfigureDefaultAssetGroup(t.Context(), func() (string, error) { t.Fatal("already configured"); return "", nil }))
	record, err := getChannelDefaultAssetGroup(DB, channel.Id)
	require.NoError(t, err)
	require.NotNil(t, record)
	assert.Equal(t, "provider-group-one", record.ProviderGroupID)

	require.NoError(t, deleteChannel(channel))
	record, err = getChannelDefaultAssetGroup(DB, channel.Id)
	require.NoError(t, err)
	assert.Nil(t, record)
}

// Test fixture for default-group bindings and tenant locking.
func (channel *Channel) ConfigureDefaultAssetGroup(ctx context.Context, create func() (string, error)) error {
	return channel.WithDefaultGroupLock(ctx, func(db *gorm.DB) error { return channel.configureDefaultAssetGroup(db, create) })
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
		record := ChannelDefaultAssetGroup{ChannelID: channel.Id, ProviderGroupID: id}
		return tx.Session(&gorm.Session{Logger: tx.Logger.LogMode(gormlogger.Silent)}).Create(&record).Error
	})
}
