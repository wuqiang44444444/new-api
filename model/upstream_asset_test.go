package model

import (
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"testing"
)

// Run in the same isolated, prefixed schema as the hosted lifecycle on all dialects.
func testAssetListIsolation(t *testing.T) {
	t.Helper()
	f := AssetListFilter{Page: 1, PageSize: 1}
	rows, total, err := ListHostedAssets(7, f)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "fhas_owner", rows[0].ID)
	assert.EqualValues(t, 1, total)
	rows, total, err = ListHostedAssets(8, f)
	require.NoError(t, err)
	assert.Empty(t, rows)
	assert.Zero(t, total)

	item := AssetSummary{ID: "Opaque ", Name: "te%_!st", MediaType: "image", GroupID: "g", Status: "processing", CreatedAt: 100}
	require.NoError(t, RecordUpstreamAsset(7, "scope-a", item))
	require.Error(t, RecordUpstreamAsset(8, "scope-a", item))
	require.NoError(t, RecordUpstreamAsset(8, "scope-b", item))
	for _, id := range []string{"Opaque", "opaque ", "unknown"} {
		owned, err := OwnsUpstreamAsset(7, "scope-a", id)
		require.NoError(t, err)
		assert.False(t, owned)
	}
	require.NoError(t, RecordUpstreamAsset(7, "scope-a", AssetSummary{ID: "older", Name: "teXX!st", Status: "ready", CreatedAt: 99}))
	require.NoError(t, RecordUpstreamAsset(8, "scope-a", AssetSummary{ID: "other", Name: "te%_!st", Status: "ready", CreatedAt: 101}))
	require.NoError(t, RefreshUpstreamAsset(8, "scope-a", item.ID, "", "deleted"))
	rows, total, err = ListUpstreamAssets(7, "scope-a", f)
	require.NoError(t, err)
	assert.EqualValues(t, 2, total)
	assert.Equal(t, []AssetSummary{item}, rows)
	f.GroupID = "G "
	rows, total, err = ListUpstreamAssets(7, "scope-a", f)
	require.NoError(t, err)
	assert.Zero(t, total)
	assert.Empty(t, rows)
	f.GroupID = ""
	f.Page = 2
	rows, total, err = ListUpstreamAssets(7, "scope-a", f)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "older", rows[0].ID)
	assert.EqualValues(t, 2, total)
	f.Page = 1
	f.Name = "TE%_!"
	rows, total, err = ListUpstreamAssets(7, "scope-a", f)
	require.NoError(t, err)
	assert.EqualValues(t, 1, total)
	assert.Equal(t, []AssetSummary{item}, rows)
	require.NoError(t, RefreshUpstreamAsset(7, "scope-a", item.ID, "", "ready"))
	require.NoError(t, RefreshUpstreamAsset(7, "scope-a", item.ID, "", "processing"))
	rows, _, err = ListUpstreamAssets(7, "scope-a", f)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "ready", rows[0].Status)
	require.NoError(t, RefreshUpstreamAsset(7, "scope-a", item.ID, "", "deleted"))
	require.NoError(t, RefreshUpstreamAsset(7, "scope-a", item.ID, "late", "ready"))
	require.Error(t, RecordUpstreamAsset(8, "scope-a", item))
	owned, err := OwnsUpstreamAsset(7, "scope-a", item.ID)
	require.NoError(t, err)
	assert.False(t, owned)
	rows, total, err = ListUpstreamAssets(7, "scope-a", f)
	require.NoError(t, err)
	assert.Empty(t, rows)
	assert.Zero(t, total)
}
