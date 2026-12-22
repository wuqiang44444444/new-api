package model

import (
	"os"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestSeedanceDispatchRecovery(t *testing.T) {
	withSeedanceChannelDB(t)
	verifyDispatchRecovery(t)
}
func verifyDispatchRecovery(t *testing.T) {
	t.Helper()
	db := DB
	require.NoError(t, db.AutoMigrate(&SeedanceGroupDispatch{}, &SeedanceSaveReceipt{}))
	first := SeedanceSave{Scope: "epoch", Receipt: SeedanceSaveReceipt{Operation: "first", Fingerprint: "intent"}}
	retry := SeedanceSave{Scope: "epoch", Receipt: SeedanceSaveReceipt{Operation: "retry"}}
	id, err := first.Claim(db, "target", "account")
	require.NoError(t, err)
	require.Empty(t, id)
	for _, account := range []string{"account", "rotated"} {
		_, err = retry.Claim(db, "target", account)
		require.ErrorIs(t, err, ErrSeedanceGroupUnconfirmed)
	}
	require.ErrorIs(t, retry.CompleteDispatch(db, "target", "foreign", false), ErrSeedanceGroupUnconfirmed)
	require.NoError(t, first.CompleteDispatch(db, "target", "group", false))
	id, err = retry.Claim(db, "target", "account")
	require.NoError(t, err)
	assert.Equal(t, "group", id)
	tx := db.Begin()
	require.NoError(t, tx.Error)
	retry.GroupID = id
	ch := seedanceTestChannel("alias", common.ChannelStatusManuallyDisabled)
	ch.Id = 51
	ch.SeedanceSave = &retry
	require.NoError(t, ch.commitSeedanceSave(tx))
	require.NoError(t, tx.Rollback().Error)
	committed, err := retry.Result()
	require.NoError(t, err)
	assert.Zero(t, committed)
	group, err := getChannelDefaultAssetGroup(db, ch.Id)
	require.NoError(t, err)
	assert.Nil(t, group)
	id, err = retry.Claim(db, "target", "account")
	require.NoError(t, err)
	assert.Equal(t, "group", id)
	recovery := SeedanceSave{Scope: "epoch", Receipt: SeedanceSaveReceipt{Operation: "recovered"}}
	_, err = recovery.Claim(db, "searchable", "same-account")
	require.NoError(t, err)
	require.NoError(t, recovery.ConfirmFound(db, "searchable", "wrong-account", "wrong-group"))
	_, err = retry.Claim(db, "searchable", "same-account")
	require.ErrorIs(t, err, ErrSeedanceGroupUnconfirmed)
	require.NoError(t, recovery.ConfirmFound(db, "searchable", "same-account", "confirmed"))
	id, err = retry.Claim(db, "searchable", "same-account")
	require.NoError(t, err)
	assert.Equal(t, "confirmed", id)
	retry.Scope = "replacement"
	id, err = retry.Claim(db, "target", "account")
	require.NoError(t, err)
	assert.Empty(t, id)
	require.NoError(t, retry.CompleteDispatch(db, "target", "", true))
	first.Receipt.ChannelID = 42
	require.NoError(t, db.Create(&first.Receipt).Error)
	channel, err := first.Result()
	require.NoError(t, err)
	assert.Equal(t, 42, channel)
	first.Receipt.Fingerprint = "changed"
	_, err = first.Result()
	require.ErrorIs(t, err, ErrSeedanceSaveConflict)
}

func TestSeedanceManagementAcrossDatabases(t *testing.T) {
	for _, target := range seedanceCrossDBTargets {
		t.Run(target.name, func(t *testing.T) {
			dsn := os.Getenv(target.env)
			if dsn == "" {
				t.Skip("disposable server database not configured")
			}
			db, err := gorm.Open(target.dialector(dsn), &gorm.Config{Logger: logger.Discard})
			require.NoError(t, err)
			conn, err := db.DB()
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, conn.Close()) })
			tables := []any{&ChannelDefaultAssetGroup{}, &SeedanceGroupDispatch{}, &SeedanceSaveReceipt{}}
			for _, table := range tables {
				require.False(t, db.Migrator().HasTable(table))
			}
			old, oldType := DB, common.MainDatabaseType()
			DB = db
			common.SetMainDatabaseType(target.database)
			t.Cleanup(func() {
				DB = old
				common.SetMainDatabaseType(oldType)
				for _, table := range tables {
					if db.Migrator().HasTable(table) {
						require.NoError(t, db.Migrator().DropTable(table))
					}
				}
			})
			require.NoError(t, db.AutoMigrate(tables...))
			var wg sync.WaitGroup
			var errs [2]error
			for i := range errs {
				wg.Add(1)
				go func() {
					defer wg.Done()
					save := SeedanceSave{Receipt: SeedanceSaveReceipt{Operation: "same"}}
					_, errs[i] = save.Claim(db, "pending", "same-account")
				}()
			}
			wg.Wait()
			if errs[0] != nil {
				errs[0], errs[1] = errs[1], errs[0]
			}
			require.NoError(t, errs[0])
			require.ErrorIs(t, errs[1], ErrSeedanceGroupUnconfirmed)
			verifyDispatchRecovery(t)
		})
	}
}
