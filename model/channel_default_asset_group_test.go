package model

import (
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
