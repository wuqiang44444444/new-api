package model

import (
	"slices"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/plugins"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSeedanceVerificationTenantChange(t *testing.T) {
	db := withSeedanceChannelDB(t)
	seedPublishedSeedanceTestArtifact(t)
	channel := assetBoundaryTestChannel("portrait", common.ChannelStatusManuallyDisabled)
	settings := dto.ChannelOtherSettings{VideoUpstreamProtocol: dto.VideoUpstreamProtocolJDCloudModelArkV3, AssetUpstreamProtocol: dto.AssetUpstreamProtocolJDCloud, AssetProvider: "new", AssetMinURLTTLSeconds: 3600, AssetVerificationMode: dto.AssetVerificationH5Redirect}
	channel.SetOtherSettings(settings)
	require.NoError(t, channel.Insert())
	require.NoError(t, db.Create(&ChannelDefaultAssetGroup{ChannelID: channel.Id, ProviderGroupID: "general"}).Error)
	scope, err := ChannelAssetReuseScope(channel.Id)
	require.NoError(t, err)
	for _, mode := range []dto.AssetVerificationMode{"invalid", dto.AssetVerificationNone, dto.AssetVerificationH5NoRedirect} {
		settings.AssetVerificationMode = mode
		channel.SetOtherSettings(settings)
		if mode == "invalid" {
			require.ErrorContains(t, channel.ValidateSettings(), "asset_verification_mode")
		}
		err = channel.UpdateWithActorAndAssetTenantConfirmation(0, false, false)
		if mode == "invalid" {
			require.ErrorContains(t, err, "asset_verification_mode")
			continue
		}
		require.NoError(t, err)
		current, err := ChannelAssetReuseScope(channel.Id)
		require.NoError(t, err)
		assert.Equal(t, scope, current)
		catalog, err := GetConfiguredSeedancePublicModels()
		require.NoError(t, err)
		require.Len(t, catalog, 1)
		assets := catalog[0].API.UpstreamAssets
		require.NotNil(t, assets)
		if mode == dto.AssetVerificationNone {
			assert.Nil(t, assets.Verification)
		} else {
			require.NotNil(t, assets.Verification)
			assert.Equal(t, "unsupported", assets.Verification.Redirect)
		}
		group, err := getChannelDefaultAssetGroup(db, channel.Id)
		require.NoError(t, err)
		require.NotNil(t, group)
		assert.Equal(t, "general", group.ProviderGroupID)
	}
	settings.AssetProvider = "second"
	channel.SetOtherSettings(settings)
	require.ErrorIs(t, channel.UpdateWithActorAndAssetTenantConfirmation(0, false, false), ErrAssetTenantReplacementUnconfirmed)
	require.NoError(t, channel.UpdateWithActorAndAssetTenantConfirmation(0, false, true))
	stored, err := GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Empty(t, stored.GetOtherSettings().AssetVerificationMode)
	current, err := ChannelAssetReuseScope(channel.Id)
	require.NoError(t, err)
	assert.NotEqual(t, scope, current)
	group, err := getChannelDefaultAssetGroup(db, channel.Id)
	require.NoError(t, err)
	assert.Nil(t, group)
	settings.AssetProvider = " HS "
	channel.SetOtherSettings(settings)
	channel.Id = 0
	require.ErrorContains(t, channel.Insert(), "asset_verification_mode")
}

func TestSeedanceVerificationProjection(t *testing.T) {
	_, info, err := jsplugin.CompileSeedanceExtension(plugins.SeedanceSource(), jsplugin.Options{}, jsplugin.SeedanceHostContract())
	require.NoError(t, err)
	for _, tc := range []struct {
		protocol dto.AssetUpstreamProtocol
		mode     dto.AssetVerificationMode
		redirect string
		enabled  bool
	}{
		{dto.AssetUpstreamProtocolJDCloud, "", "", false},
		{dto.AssetUpstreamProtocolJDCloud, dto.AssetVerificationH5Redirect, "required", true},
		{dto.AssetUpstreamProtocolJDCloud, dto.AssetVerificationH5NoRedirect, "unsupported", true},
		{dto.AssetUpstreamProtocolJDCloud, dto.AssetVerificationNone, "", false},
		{dto.AssetUpstreamProtocolVolcengineAction, "", "required", true},
		{dto.AssetUpstreamProtocolBytePlusAction, "", "required", true},
		{dto.AssetUpstreamProtocolCMCCAICCV2, "", "unsupported", true},
		{dto.AssetUpstreamProtocolArkAssetsV1, "", "", true},
		{dto.AssetUpstreamProtocolMoxingVolcAssetsV1, "", "", true},
		{dto.AssetUpstreamProtocolFunCloudHosted, "", "", false},
	} {
		t.Run(string(tc.protocol)+"/"+string(tc.mode), func(t *testing.T) {
			t.Parallel()
			declaration := info.Configuration.Asset(string(tc.protocol))
			require.NotNil(t, declaration)
			effective, err := declaration.EffectiveAsset("future", tc.mode)
			require.NoError(t, err)
			api := seedancePublicAssetAPIWithDeclaration("portrait", tc.protocol, 3600, "scope", effective)
			assert.Equal(t, tc.enabled, slices.ContainsFunc(api.Operations, func(op dto.PublicAPIOperation) bool {
				return op.Operation == "get_asset_group_verification" && op.Supported
			}))
			assert.Equal(t, tc.enabled, slices.Contains(api.Media, dto.PublicAssetMedia{Kind: "real_person", MediaType: "image", AssetGroupRequirement: "required"}))
			if tc.redirect == "" {
				assert.Nil(t, api.Verification)
			} else {
				require.NotNil(t, api.Verification)
				assert.Equal(t, tc.redirect, api.Verification.Redirect)
			}
			raw, err := common.Marshal(api)
			require.NoError(t, err)
			for _, hidden := range []string{"future", "h5_", "jdcloud", "excludedProviders", "redirectRequiredProviders", "asset_provider"} {
				assert.NotContains(t, string(raw), hidden)
			}
		})
	}
}
