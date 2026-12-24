package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Uses the hosted lifecycle's prefixed PostgreSQL, MySQL and SQLite schemas.
func testGroupListIsolation(t *testing.T) {
	t.Helper()
	f := AssetGroupListFilter{Page: 1, PageSize: 20}
	rows, total, err := ListHostedAssetGroups(7, f)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.EqualValues(t, 1, total)
	assert.Equal(t, "fhgrp_owner", rows[0].ID)
	assert.Equal(t, AssetKindGeneral, rows[0].GroupKind)
	rows, total, err = ListHostedAssetGroups(8, f)
	require.NoError(t, err)
	assert.Empty(t, rows)
	assert.Zero(t, total)

	const scope = "scope-1"
	require.NoError(t, recordUpstreamAssetGroup(assetCatalogDB(), 7, scope, "Group ", "one%", "desc"))
	require.Error(t, recordUpstreamAssetGroup(assetCatalogDB(), 8, scope, "Group ", "other", ""))
	require.NoError(t, recordUpstreamAssetGroup(assetCatalogDB(), 8, scope, "Group", "two", ""))
	require.NoError(t, recordUpstreamAssetGroup(assetCatalogDB(), 7, "scope-2", "Group ", "three", ""))
	for _, wrong := range []string{"Group", "group ", "foreign"} {
		owned, err := OwnsUpstreamAssetGroup(7, scope, wrong, "")
		require.NoError(t, err)
		assert.False(t, owned)
	}
	require.NoError(t, RecordAssetVerificationOwner(7, scope, "first"))
	require.NoError(t, RecordAssetVerificationOwner(8, scope, "second"))
	require.Error(t, RecordAssetVerificationOwner(8, scope, "first"))
	rows, total, err = ListUpstreamAssetGroups(7, scope, f)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.EqualValues(t, 1, total)
	assert.Equal(t, "one%", rows[0].Name)
	assert.Equal(t, "Group ", rows[0].ID)
	assert.Equal(t, "desc", rows[0].Description)
	require.Error(t, confirmVerifiedAssetGroup(assetCatalogDB(), 8, scope, "first", "person"))
	require.Error(t, confirmVerifiedAssetGroup(assetCatalogDB(), 7, scope, "first", "Group"))
	require.NoError(t, confirmVerifiedAssetGroup(assetCatalogDB(), 7, scope, "first", "person"))
	require.NoError(t, confirmVerifiedAssetGroup(assetCatalogDB(), 7, scope, "first", "person"))
	require.Error(t, confirmVerifiedAssetGroup(assetCatalogDB(), 7, scope, "first", "other"))
	require.Error(t, confirmVerifiedAssetGroup(assetCatalogDB(), 8, scope, "second", "person"))
	require.Error(t, recordUpstreamAssetGroup(assetCatalogDB(), 7, scope, "person", "wrong kind", ""))
	owned, err := OwnsUpstreamAssetGroup(7, scope, "person", AssetKindGeneral)
	require.NoError(t, err)
	assert.False(t, owned)
	owned, err = OwnsUpstreamAssetGroup(7, scope, "person", AssetKindRealPerson)
	require.NoError(t, err)
	assert.True(t, owned)
	f.GroupKind = AssetKindRealPerson
	rows, total, err = ListUpstreamAssetGroups(7, scope, f)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.EqualValues(t, 1, total)
	assert.Equal(t, "person", rows[0].ID)
	f.GroupKind = ""
	f.PageSize = 1
	rows, total, err = ListUpstreamAssetGroups(7, scope, f)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.EqualValues(t, 2, total)
	f.Page = 2
	next, total, err := ListUpstreamAssetGroups(7, scope, f)
	require.NoError(t, err)
	require.Len(t, next, 1)
	assert.EqualValues(t, 2, total)
	assert.NotEqual(t, rows[0].ID, next[0].ID)
}

func testDefaultGroupOwnershipConflict(t *testing.T) {
	t.Helper()
	channel := seedanceTestChannel("group-test", common.ChannelStatusEnabled)
	channel.SetOtherSettings(dto.ChannelOtherSettings{VideoUpstreamProtocol: dto.VideoUpstreamProtocolJDCloudModelArkV3, AssetUpstreamProtocol: dto.AssetUpstreamProtocolJDCloud, AssetProvider: "tdapi", AssetMinURLTTLSeconds: 60})
	require.NoError(t, DB.Create(channel).Error)
	require.NoError(t, ensureChannelAssetScopeIdentityTx(DB, channel))
	scope, err := ChannelAssetReuseScope(channel.Id)
	require.NoError(t, err)
	require.NoError(t, channel.RegisterCustomerGroup(7, scope, AssetGroupSummary{ID: "customer", Name: "demo"}, ""))
	require.NoError(t, DB.AutoMigrate(&SeedanceSaveReceipt{}))
	channel.SeedanceSave = &SeedanceSave{GroupID: "customer", Receipt: SeedanceSaveReceipt{Operation: "test-binding"}}
	require.Error(t, DB.Transaction(func(tx *gorm.DB) error { return channel.commitSeedanceSave(tx) }))
	channel.SeedanceSave.GroupID = "internal"
	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error { return channel.commitSeedanceSave(tx) }))
	require.Error(t, channel.RegisterCustomerGroup(7, scope, AssetGroupSummary{ID: "internal"}, ""))
	require.NoError(t, RecordAssetVerificationOwner(7, scope, "test-session"))
	require.Error(t, channel.RegisterCustomerGroup(7, scope, AssetGroupSummary{ID: "internal"}, "test-session"))
	require.NoError(t, channel.RegisterCustomerGroup(7, scope, AssetGroupSummary{ID: "verified"}, "test-session"))
	require.NoError(t, channel.RegisterCustomerGroup(7, scope, AssetGroupSummary{ID: "verified"}, "test-session"))
	require.NoError(t, replaceChannelAssetScopeIdentityTx(DB, channel))
	require.Error(t, channel.RegisterCustomerGroup(7, scope, AssetGroupSummary{ID: "late"}, ""))
	rows, total, err := ListUpstreamAssetGroups(7, scope, AssetGroupListFilter{Page: 1, PageSize: 20})
	require.NoError(t, err)
	assert.EqualValues(t, 2, total)
	assert.Len(t, rows, 2)
}
