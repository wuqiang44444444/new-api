package model

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"testing"
)

func testUpstreamVideoReferenceOwnership(t *testing.T) {
	t.Helper()
	ch := seedanceTestChannel("reference-test", common.ChannelStatusEnabled)
	ch.SetOtherSettings(dto.ChannelOtherSettings{VideoUpstreamProtocol: dto.VideoUpstreamProtocolJDCloudModelArkV3, AssetUpstreamProtocol: dto.AssetUpstreamProtocolJDCloud, AssetProvider: "tdapi", AssetMinURLTTLSeconds: 60})
	require.NoError(t, DB.Create(ch).Error)
	require.NoError(t, ensureChannelAssetScopeIdentityTx(DB, ch))
	scope, err := ChannelAssetReuseScope(ch.Id)
	require.NoError(t, err)
	item := AssetSummary{ID: "material", Status: "ready", MediaType: "image"}
	require.NoError(t, RecordUpstreamAssetReference(7, scope, item, " activated "))
	require.NoError(t, ConfirmUpstreamAssetReference(7, scope, item.ID, " activated "))
	require.ErrorIs(t, ConfirmUpstreamAssetReference(7, scope, item.ID, "other"), ErrAssetReferenceConflict)
	require.NoError(t, RecordUpstreamAsset(7, scope, AssetSummary{ID: "sound", Status: "ready", MediaType: "audio"}))
	require.NoError(t, RecordUpstreamAsset(7, scope, AssetSummary{ID: "movie", Status: "ready", MediaType: "video"}))
	refs := map[string]string{" activated ": "image", "movie": "video", "sound": "audio"}
	ok, err := ch.OwnsVideoReferences(t.Context(), 7, refs)
	require.NoError(t, err)
	require.True(t, ok)
	keys, err := ch.AuthorizedVideoAssetKeys(t.Context(), 7, refs)
	require.NoError(t, err)
	require.Len(t, keys, 3)
	require.NoError(t, RecordAssetInference(8, nil, keys, 500))
	require.NoError(t, RecordAssetInference(7, nil, keys, 300))
	require.NoError(t, RecordAssetInference(7, nil, keys, 100))
	item.ProviderUpdateTime = 200
	require.NoError(t, ConfirmUpstreamAssetDetails(7, scope, item.ID, " activated ", item))
	item.Status, item.ProviderUpdateTime, item.FailedWithError = "failed", 100, true
	require.NoError(t, RefreshAssetDetails(7, scope, item.ID, item))
	require.ErrorIs(t, ConfirmUpstreamAssetDetails(7, scope, item.ID, " activated ", item), ErrAssetReferenceConflict)
	detail, err := OwnedAssetSummary(7, scope, item.ID)
	require.NoError(t, err)
	require.NotNil(t, detail)
	assert.EqualValues(t, 300, detail.LastInferenceTime)
	assert.EqualValues(t, 200, detail.ProviderUpdateTime)
	assert.Equal(t, "ready", detail.Status)
	assert.False(t, detail.FailedWithError)
	for _, id := range []string{"activated", "material", "other"} {
		ok, err = ch.OwnsVideoReferences(t.Context(), 7, map[string]string{id: "image"})
		require.NoError(t, err)
		assert.False(t, ok)
	}
	ok, err = ch.OwnsVideoReferences(t.Context(), 8, refs)
	require.NoError(t, err)
	assert.False(t, ok)
	owned, err := OwnsUpstreamAsset(7, scope, " activated ")
	require.NoError(t, err)
	assert.False(t, owned)
	require.Error(t, RecordUpstreamAsset(8, scope, AssetSummary{ID: " activated ", Status: "ready"}))
	require.ErrorIs(t, RecordUpstreamAssetReference(8, scope, AssetSummary{ID: "new", Status: "ready"}, "movie"), ErrAssetReferenceConflict)
	owned, err = OwnsUpstreamAsset(8, scope, "new")
	require.NoError(t, err)
	assert.False(t, owned)
	_, total, err := ListUpstreamAssets(7, scope, AssetListFilter{Page: 1, PageSize: 10})
	require.NoError(t, err)
	assert.EqualValues(t, 3, total)
	stale := *ch
	stale.Key = "changed"
	_, err = stale.OwnsVideoReferences(t.Context(), 7, refs)
	require.Error(t, err)
	require.NoError(t, RefreshUpstreamAsset(7, scope, item.ID, "", "deleted"))
	require.ErrorIs(t, ConfirmUpstreamAssetReference(7, scope, item.ID, " activated "), ErrAssetReferenceConflict)
	ok, err = ch.OwnsVideoReferences(t.Context(), 7, refs)
	require.NoError(t, err)
	assert.False(t, ok)
	require.ErrorIs(t, ConfirmUpstreamAssetReference(7, scope, "movie", "material"), ErrAssetReferenceConflict)
	require.ErrorIs(t, ConfirmUpstreamAssetReference(7, scope, "movie", " activated "), ErrAssetReferenceConflict)
}
