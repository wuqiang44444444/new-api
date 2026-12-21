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

func TestSeedanceAssetListScopeAndObservation(t *testing.T) {
	withSeedanceChannelDB(t)
	verifyAssetListScopeAndObservation(t)
}
func verifyAssetListScopeAndObservation(t *testing.T) {
	t.Helper()
	db := DB
	require.NoError(t, db.AutoMigrate(&AssetCreationRecord{}, &FunCloudHostedAssetGroup{}))
	ctx := t.Context()
	a := AssetListScope{User: 1, App: 7, Domain: "domain", Kind: "asset", Model: "current"}
	b := a
	b.App = 8
	for _, s := range []AssetListScope{a, b} {
		id := "A"
		if s.App == 7 {
			id = "A "
		}
		require.NoError(t, s.Observe(ctx, "", AssetListItem{ID: id, Status: "processing"}, false))
	}
	require.NoError(t, b.Observe(ctx, "A ", AssetListItem{ID: "A"}, false))
	rows, _, err := a.Page(ctx, AssetPosition{}, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "A ", rows[0].ID)
	require.NoError(t, b.Observe(ctx, "A ", AssetListItem{ID: "B", Reference: "asset://B", Status: "ready"}, false))
	require.NoError(t, a.Observe(ctx, "", AssetListItem{ID: "C"}, false))
	rows, next, err := a.Page(ctx, AssetPosition{}, 1)
	require.NoError(t, err)
	require.NotNil(t, next)
	require.Len(t, rows, 1)
	assert.Equal(t, "C", rows[0].ID)
	rows, _, err = a.Page(ctx, *next, 1)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "B", rows[0].ID)
	assert.Equal(t, "current", rows[0].Model)
	require.NoError(t, b.Observe(ctx, "B", AssetListItem{}, true))
	require.NoError(t, a.Observe(ctx, "A ", AssetListItem{ID: "B"}, false))
	rows, _, err = a.Page(ctx, AssetPosition{}, 10)
	require.NoError(t, err)
	assert.Len(t, rows, 1)
	for _, scope := range []AssetListScope{{User: 2, App: 7, Domain: "domain", Kind: "asset"}, {User: 1, App: 7, Domain: "new", Kind: "asset"}, {User: 1, App: 9, Domain: "domain", Kind: "asset"}} {
		rows, _, err = scope.Page(ctx, AssetPosition{}, 10)
		require.NoError(t, err)
		assert.Empty(t, rows)
	}
	require.NoError(t, db.Create(&[]FunCloudHostedAssetGroup{{ID: "old", UserID: 1}, {ID: "mine", UserID: 1, CreatorAppID: &a.App}, {ID: "other", UserID: 1, CreatorAppID: &b.App}}).Error)
	a.Domain, a.Kind = hostedPlatformReuseScope, "asset_group"
	rows, _, err = a.Page(ctx, AssetPosition{}, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "mine", rows[0].ID)
	require.NoError(t, db.Migrator().DropTable(&AssetCreationRecord{}))
	_, _, err = b.Page(ctx, AssetPosition{}, 10)
	assert.Error(t, err)
}

// Uses only the existing opt-in disposable Seedance database fixtures.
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
			tables := []any{&ChannelDefaultAssetGroup{}, &SeedanceGroupDispatch{}, &SeedanceSaveReceipt{}, &AssetCreationRecord{}, &FunCloudHostedAssetGroup{}}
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
			verifyAssetListScopeAndObservation(t)
		})
	}
}
