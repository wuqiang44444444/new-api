package model

import (
	"os"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestVideoImageGroupAcrossServerDatabases(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		withSeedanceChannelDB(t)
		verifyHostedVideoGroupTenant(t)
	})
	for _, target := range seedanceCrossDBTargets {
		t.Run(target.name, func(t *testing.T) {
			dsn := os.Getenv(target.env)
			if dsn == "" {
				t.Skip("disposable server database not configured")
			}
			db, err := gorm.Open(target.dialector(dsn), &gorm.Config{Logger: logger.Discard})
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
			tables := []any{&Channel{}, &TaskPlugin{}, &ChannelAssetCredential{}, &Ability{}, &ChannelAssetScopeIdentity{}, &ChannelDefaultAssetGroup{}}
			for _, table := range tables {
				require.False(t, db.Migrator().HasTable(table))
			}
			previous, dialect := DB, common.MainDatabaseType()
			DB = db
			common.SetMainDatabaseType(target.database)
			t.Cleanup(func() {
				DB = previous
				common.SetMainDatabaseType(dialect)
				require.NoError(t, db.Migrator().DropTable(tables...))
			})
			require.NoError(t, db.AutoMigrate(tables...))
			verifyHostedVideoGroupTenant(t)
		})
	}
}

func verifyHostedVideoGroupTenant(t *testing.T) {
	t.Helper()
	seedPublishedSeedanceTestArtifact(t)
	ch := assetBoundaryTestChannel("customer", common.ChannelStatusManuallyDisabled)
	settings := dto.ChannelOtherSettings{VideoUpstreamProtocol: dto.VideoUpstreamProtocolJDCloudModelArkV3, AssetUpstreamProtocol: dto.AssetUpstreamProtocolNone}
	ch.SetOtherSettings(settings)
	require.ErrorContains(t, ValidateSeedanceChannelModelUniqueness(DB, ch), "provider is required")
	settings.AssetProvider = "ry"
	ch.SetOtherSettings(settings)
	require.ErrorContains(t, ValidateSeedanceChannelModelUniqueness(DB, ch), "positive URL TTL")
	settings.AssetMinURLTTLSeconds = 3600
	ch.SetOtherSettings(settings)
	require.NoError(t, ch.ValidateSettings())
	require.NoError(t, ch.Insert())
	original, err := GetChannelById(ch.Id, true)
	require.NoError(t, err)
	assert.Equal(t, "ry", original.GetOtherSettings().AssetProvider)
	initialScope, err := ChannelAssetReuseScope(ch.Id)
	require.NoError(t, err)
	unexpected := func() (string, error) { t.Fatal("unexpected duplicate group creation"); return "", nil }
	require.NoError(t, original.ConfigureDefaultAssetGroup(t.Context(), func() (string, error) {
		require.ErrorIs(t, original.ConfigureDefaultAssetGroup(t.Context(), unexpected), ErrDefaultAssetGroupBusy)
		return " original ", nil
	}))
	require.NoError(t, original.ConfigureDefaultAssetGroup(t.Context(), unexpected))
	settings.AssetProviderProject = "replacement"
	ch.SetOtherSettings(settings)
	require.ErrorIs(t, ch.UpdateWithActorAndAssetTenantConfirmation(0, false, false), ErrAssetTenantReplacementUnconfirmed)
	require.NoError(t, ch.UpdateWithActorAndAssetTenantConfirmation(0, false, true))
	group, err := ch.DefaultAssetGroup(t.Context())
	require.NoError(t, err)
	assert.Nil(t, group)
	require.NoError(t, ch.ConfigureDefaultAssetGroup(t.Context(), func() (string, error) { return " new ", nil }))
	_, err = original.DefaultAssetGroup(t.Context())
	require.ErrorContains(t, err, "asset tenant changed")
	require.ErrorContains(t, original.ConfigureDefaultAssetGroup(t.Context(), func() (string, error) { return "late", nil }), "asset tenant changed")
	group, err = ch.DefaultAssetGroup(t.Context())
	require.NoError(t, err)
	require.NotNil(t, group)
	assert.Equal(t, " new ", group.ProviderGroupID)
	replacementScope, err := ChannelAssetReuseScope(ch.Id)
	require.NoError(t, err)
	assert.NotEqual(t, initialScope, replacementScope)
	assert.NotEqual(t, hostedPlatformReuseScope, replacementScope)
}

func TestVideoImageFundingDoesNotReserveOrReset(t *testing.T) {
	db := withSeedanceChannelDB(t)
	require.NoError(t, db.AutoMigrate(&User{}, &UserSubscription{}, &SubscriptionPlan{}))
	plan := SubscriptionPlan{Id: 8154, QuotaResetPeriod: SubscriptionResetCustom, QuotaResetCustomSeconds: 60}
	require.NoError(t, db.Create(&plan).Error)
	t.Cleanup(func() { InvalidateSubscriptionPlanCache(plan.Id) })
	user := User{Username: "preflight", Quota: 20}
	require.NoError(t, db.Create(&user).Error)
	now := common.GetTimestamp()
	require.ErrorIs(t, CheckVideoImageFunding(t.Context(), user.Id, 0, true, 0, "subscription_only"), ErrTaskAttemptSubscriptionUnavailable)
	require.NoError(t, CheckVideoImageFunding(t.Context(), user.Id, 0, true, 0, "subscription_first"))
	sub := UserSubscription{UserId: user.Id, PlanId: plan.Id, Status: "active", StartTime: now - 125, EndTime: now + 3600, AmountTotal: 10, AmountUsed: 10, NextResetTime: now + 30}
	require.NoError(t, db.Create(&sub).Error)
	for _, tc := range []struct {
		name, pref     string
		total, next    int64
		overflow, want bool
	}{
		{"exhausted", "subscription_only", 10, now + 30, true, false},
		{"forbidden", "subscription_first", 10, now + 30, false, false},
		{"overflow", "subscription_first", 10, now + 30, true, true},
		{"wallet", "wallet_first", 10, now + 30, false, true},
		{"reset", "subscription_only", 10, now - 60, false, true},
		{"reset insufficient", "subscription_only", 9, now - 60, false, false},
		{"unlimited", "subscription_only", 0, now + 30, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sub.NextResetTime, sub.AmountTotal, sub.AllowWalletOverflow = tc.next, tc.total, tc.overflow
			require.NoError(t, db.Save(&sub).Error)
			err := CheckVideoImageFunding(t.Context(), user.Id, 0, true, 10, tc.pref)
			if tc.want {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, ErrTaskAttemptSubscriptionUnavailable)
			}
			var saved UserSubscription
			require.NoError(t, db.First(&saved, sub.Id).Error)
			assert.Equal(t, tc.next, saved.NextResetTime)
			assert.EqualValues(t, 10, saved.AmountUsed)
		})
	}
}
