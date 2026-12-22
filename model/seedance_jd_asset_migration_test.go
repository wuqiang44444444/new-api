package model

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestJDAssetPluginUpgradeAndRollbackPreserveTenant(t *testing.T) {
	db := withSeedanceChannelDB(t)
	seedPublishedSeedanceTestArtifact(t)
	next, err := GetTaskPluginVersion("seedance-link", "")
	require.NoError(t, err)
	// A stored historical artifact advertises only the fixed RY protocol.
	old := *next
	old.Id, old.Version, old.Active = 0, "1.8.4", false
	source := strings.NewReplacer(`directJDReferencePair: true,`, "", `videoImageAssetProtocol: "jdcloud_assets_v1",`, "", next.Version, old.Version, "jdcloud_assets_v1", "jdcloud_ry_assets_v1").Replace(string(next.Source))
	source = regexp.MustCompile(`(?m)^\s*verification: \{\s*modes:[^}]*\},`).ReplaceAllString(source, "")
	old.Source, old.SourceHash = LongText(source), fmt.Sprintf("%x", common.Sha256Raw([]byte(source)))
	require.NoError(t, SaveTaskPlugin(&old))
	require.NoError(t, ActivateTaskPlugin(old.Key, old.Version))

	hosted := assetBoundaryTestChannel("hosted-alias", common.ChannelStatusManuallyDisabled)
	hostedSettings := dto.ChannelOtherSettings{VideoUpstreamProtocol: dto.VideoUpstreamProtocolJDCloudModelArkV3, AssetUpstreamProtocol: dto.AssetUpstreamProtocolNone}
	hosted.SetOtherSettings(hostedSettings)
	require.NoError(t, db.Create(hosted).Error)
	err = PromoteEmbeddedSeedancePlugin(next.Version, next.SourceHash)
	require.ErrorContains(t, err, fmt.Sprintf("%d [asset_provider, asset_min_url_ttl_seconds]", hosted.Id))
	preview, err := GetSeedanceChannelEditorConfiguration()
	require.NoError(t, err)
	assert.Equal(t, old.Version, preview.Version)
	assert.Empty(t, preview.Configuration.VideoImageAssetProtocol("jdcloud_modelark_v3"))
	assert.Equal(t, next.Version, preview.PendingVersion)
	require.NotNil(t, preview.PendingImageAssets["jdcloud_modelark_v3"])
	hostedSettings.AssetProvider = "ry"
	hostedSettings.AssetMinURLTTLSeconds = 3600
	hosted.SetOtherSettings(hostedSettings)
	hosted.SeedancePluginVersion = old.Version
	require.NoError(t, hosted.UpdateWithActorAndAssetTenantConfirmation(0, false, true))
	hosted, err = GetChannelById(hosted.Id, true)
	require.NoError(t, err)
	assert.Equal(t, "ry", hosted.GetOtherSettings().AssetProvider)
	assert.Equal(t, dto.AssetUpstreamProtocolNone, hosted.GetOtherSettings().AssetUpstreamProtocol)
	channel := assetBoundaryTestChannel("customer-alias", common.ChannelStatusManuallyDisabled)
	channel.OtherSettings = `{"video_upstream_protocol":"jdcloud_modelark_v3","asset_upstream_protocol":"jdcloud_ry_assets_v1","asset_provider_project":"studio","asset_min_url_ttl_seconds":3600,"other_setting":9007199254740993}`
	require.NoError(t, db.Create(channel).Error)
	require.NoError(t, ensureChannelAssetScopeIdentityTx(db, channel))
	require.NoError(t, DB.Create(&ChannelDefaultAssetGroup{ChannelID: channel.Id, ProviderGroupID: " group-A "}).Error)
	scope, err := ChannelAssetReuseScope(channel.Id)
	require.NoError(t, err)
	require.ErrorContains(t, PromoteEmbeddedSeedancePlugin(next.Version, next.SourceHash), "default_asset_group")
	require.NoError(t, db.Create(&ChannelDefaultAssetGroup{ChannelID: hosted.Id, ProviderGroupID: "hosted-prepare"}).Error)
	for _, target := range []*TaskPlugin{next, next, &old, next} {
		if target == next {
			require.NoError(t, PromoteEmbeddedSeedancePlugin(target.Version, target.SourceHash))
		} else {
			require.NoError(t, ActivateTaskPlugin(target.Key, target.Version))
		}
		loaded, err := GetChannelById(channel.Id, true)
		require.NoError(t, err)
		got := loaded.GetOtherSettings()
		if target == next {
			assert.Equal(t, dto.AssetUpstreamProtocolJDCloud, got.AssetUpstreamProtocol)
			assert.Equal(t, "ry", got.AssetProvider)
		} else {
			assert.Equal(t, dto.AssetUpstreamProtocolJDCloudRY, got.AssetUpstreamProtocol)
			assert.Empty(t, got.AssetProvider)
		}
		assert.Contains(t, loaded.OtherSettings, "9007199254740993")
		assert.Equal(t, "studio", got.AssetProviderProject)
		kept, err := ChannelAssetReuseScope(channel.Id)
		require.NoError(t, err)
		assert.Equal(t, scope, kept)
		group, err := getChannelDefaultAssetGroup(DB, channel.Id)
		require.NoError(t, err)
		require.NotNil(t, group)
		assert.Equal(t, " group-A ", group.ProviderGroupID)
	}

	preview, err = GetSeedanceChannelEditorConfiguration()
	require.NoError(t, err)
	assert.Empty(t, preview.PendingImageAssets)
	assert.Equal(t, "jdcloud_assets_v1", preview.Configuration.VideoImageAssetProtocol("jdcloud_modelark_v3"))
	// A disabled channel still owns its settings. Even a legacy-compatible
	// RY tenant blocks rollback while its verification mode is enabled.
	verified, err := GetChannelById(channel.Id, true)
	require.NoError(t, err)
	settings := verified.GetOtherSettings()
	settings.AssetVerificationMode = "h5_no_redirect"
	verified.SetOtherSettings(settings)
	require.ErrorContains(t, verified.UpdateWithActorAndAssetTenantConfirmation(0, false, false), "asset_verification_mode")
	settings.AssetVerificationMode = "h5_redirect"
	verified.SetOtherSettings(settings)
	require.NoError(t, verified.UpdateWithActorAndAssetTenantConfirmation(0, false, false))
	require.ErrorContains(t, ActivateTaskPlugin(old.Key, old.Version), "incompatible")
	verified, err = GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, settings.AssetVerificationMode, verified.GetOtherSettings().AssetVerificationMode)
	assert.Equal(t, dto.AssetUpstreamProtocolJDCloud, verified.GetOtherSettings().AssetUpstreamProtocol)
	settings.AssetVerificationMode = ""
	verified.SetOtherSettings(settings)
	require.NoError(t, verified.UpdateWithActorAndAssetTenantConfirmation(0, false, false))
	require.NoError(t, ActivateTaskPlugin(old.Key, old.Version))
	require.NoError(t, PromoteEmbeddedSeedancePlugin(next.Version, next.SourceHash))
	other := assetBoundaryTestChannel("new-alias", common.ChannelStatusManuallyDisabled)
	other.SetOtherSettings(dto.ChannelOtherSettings{VideoUpstreamProtocol: dto.VideoUpstreamProtocolJDCloudModelArkV3,
		AssetUpstreamProtocol: dto.AssetUpstreamProtocolJDCloud, AssetProvider: "vy", AssetMinURLTTLSeconds: 3600})
	require.NoError(t, db.Create(other).Error)
	require.ErrorContains(t, ActivateTaskPlugin(old.Key, old.Version), "incompatible")
	active, err := GetTaskPluginVersion(next.Key, "")
	require.NoError(t, err)
	assert.Equal(t, next.Version, active.Version)
	// Failed downgrade must roll back the preceding RY edit as well.
	require.NoError(t, db.First(channel, channel.Id).Error)
	assert.Equal(t, "ry", channel.GetOtherSettings().AssetProvider)
}

func TestJDAssetProviderChangeRequiresTenantReplacement(t *testing.T) {
	withSeedanceChannelDB(t)
	seedPublishedSeedanceTestArtifact(t)
	channel := assetBoundaryTestChannel("customer-alias", common.ChannelStatusManuallyDisabled)
	settings := dto.ChannelOtherSettings{VideoUpstreamProtocol: dto.VideoUpstreamProtocolJDCloudModelArkV3,
		AssetUpstreamProtocol: dto.AssetUpstreamProtocolJDCloud, AssetMinURLTTLSeconds: 3600, AssetProvider: "　 "}
	channel.SetOtherSettings(settings)
	require.ErrorContains(t, channel.ValidateSettings(), "provider is required")
	settings.AssetProvider = " ry "
	channel.SetOtherSettings(settings)
	require.NoError(t, channel.ValidateSettings())
	require.Equal(t, "ry", channel.GetOtherSettings().AssetProvider)
	require.NoError(t, channel.Insert())
	require.NoError(t, DB.Create(&ChannelDefaultAssetGroup{ChannelID: channel.Id, ProviderGroupID: "group-A"}).Error)
	scope, err := ChannelAssetReuseScope(channel.Id)
	require.NoError(t, err)
	settings.AssetProvider = "tdapi"
	channel.SetOtherSettings(settings)
	err = channel.UpdateWithActorAndAssetTenantConfirmation(0, false, false)
	require.ErrorIs(t, err, ErrAssetTenantReplacementUnconfirmed)
	assert.Equal(t, []string{"asset_provider"}, AssetTenantReplacementChangedFields(err))
	stored, err := GetChannelById(channel.Id, true)
	require.NoError(t, err)
	require.Equal(t, "ry", stored.GetOtherSettings().AssetProvider)
	require.NoError(t, channel.UpdateWithActorAndAssetTenantConfirmation(0, false, true))
	updated, err := ChannelAssetReuseScope(channel.Id)
	require.NoError(t, err)
	assert.NotEqual(t, scope, updated)
	group, err := getChannelDefaultAssetGroup(DB, channel.Id)
	require.NoError(t, err)
	assert.Nil(t, group)

	// A late reply to the previous tenant must not overwrite the new group's ID.
	require.NoError(t, channel.ConfigureDefaultAssetGroup(t.Context(), func() (string, error) { return "tdapi-group", nil }))
	require.ErrorContains(t, stored.ConfigureDefaultAssetGroup(t.Context(), func() (string, error) { return "late-ry-group", nil }), "asset tenant changed")
	group, err = getChannelDefaultAssetGroup(DB, channel.Id)
	require.NoError(t, err)
	require.NotNil(t, group)
	assert.Equal(t, "tdapi-group", group.ProviderGroupID)
}
