package model

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/plugins"
	kitdto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/hashicorp/go-version"
	"gorm.io/gorm"
)

type SeedancePluginConfiguration struct {
	// Management-only preview. Never part of the active execution declaration.
	PendingImageAssets map[string]*jsplugin.SeedanceAssetConfiguration `json:"pendingImageAssets,omitempty"`
	PendingVersion     string                                          `json:"pendingVersion,omitempty"`
	Version            string                                          `json:"version"`
	Configuration      *jsplugin.SeedanceChannelConfiguration          `json:"configuration"`
	draftEnabled       bool
}

// GetSeedancePluginConfiguration is the administrative declaration projection.
// It does not return source code, Channel values or Provider credentials.
func GetSeedancePluginConfiguration() (*SeedancePluginConfiguration, error) {
	active, err := GetTaskPluginVersion(jsplugin.SeedancePluginKey, "")
	if err != nil {
		return nil, err
	}
	return compileSeedancePluginConfiguration(active)
}

// Only the channel editor can preview additional settings for an upgrade.
func GetSeedanceChannelEditorConfiguration() (*SeedancePluginConfiguration, error) {
	snapshot, err := GetSeedancePluginConfiguration()
	if err != nil {
		return nil, err
	}
	configuration := snapshot.Configuration
	current, err := version.NewVersion(snapshot.Version)
	if err != nil || configuration == nil {
		return snapshot, nil
	}
	target, err := version.NewVersion(plugins.SeedanceVersion())
	if err != nil || !target.GreaterThan(current) {
		return snapshot, nil
	}
	_, info, err := jsplugin.CompileSeedanceExtension(plugins.SeedanceSource(), jsplugin.Options{}, jsplugin.SeedanceHostContract())
	if err != nil {
		return nil, err
	}
	if info.Configuration == nil {
		return snapshot, nil
	}
	for _, video := range info.Configuration.Videos {
		if video.VideoImageAssetProtocol == "" || configuration.VideoImageAssetProtocol(video.Protocol) != "" {
			continue
		}
		if snapshot.PendingImageAssets == nil {
			snapshot.PendingImageAssets = make(map[string]*jsplugin.SeedanceAssetConfiguration)
		}
		snapshot.PendingVersion = target.String()
		snapshot.PendingImageAssets[video.Protocol] = info.Configuration.Asset(video.VideoImageAssetProtocol)
	}
	return snapshot, nil
}

// PinSeedanceChannelConfigurationInput checks the form's declared version and
// carries it into the Channel write transaction without adding a database column.
// A v1 form is pinned too, so promotion to v2 during its save cannot bypass the
// later check. Bulk/status operations validate persisted values under the lock.
func PinSeedanceChannelConfigurationInput(channel *Channel) error {
	if channel == nil || channel.Type != constant.ChannelTypeSeedanceLink {
		return nil
	}
	settings, err := seedanceChannelConfigurationValues(channel)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(jsplugin.SeedanceHostContract().Protocols, func(protocol jsplugin.SeedanceExtensionProtocol) bool {
		return protocol.Name == string(settings.VideoUpstreamProtocol)
	}) {
		return nil
	}
	active, err := GetTaskPluginVersion(jsplugin.SeedancePluginKey, "")
	if err != nil {
		return errors.New("Seedance plugin configuration is unavailable")
	}
	if (active.APIVersion >= jsplugin.SeedanceConfigurationAPIVersion || channel.SeedancePluginVersion != "") && channel.SeedancePluginVersion != active.Version {
		return errors.New("Seedance plugin configuration changed; reload the channel form")
	}
	channel.SeedancePluginVersion = active.Version
	return nil
}

// Lock configuration publication before inspecting an active version. The same
// transaction lock is used by Channel configuration writes. Ordinary activation
// only reads channels. The JD protocol migration conditionally updates matching
// settings in this transaction and must abort on a conflicting edit.
func lockSeedancePluginConfiguration(tx *gorm.DB, key string) error {
	if key != jsplugin.SeedancePluginKey {
		return nil
	}
	// PostgreSQL has no gap lock when the key has no versions yet. Use a
	// transaction advisory lock for that first-publication window as well.
	// MySQL's indexed UPDATE locks the key range; SQLite reserves the writer.
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(?, hashtext(?))", int32(0x53644e63), key).Error; err != nil {
			return err
		}
	}
	return tx.Model(&TaskPlugin{}).Where(&TaskPlugin{Key: key}).
		UpdateColumn("source_hash", gorm.Expr("source_hash")).Error
}

func seedanceConfigurationForArtifact(plugin *TaskPlugin) (*jsplugin.SeedanceChannelConfiguration, error) {
	snapshot, err := compileSeedancePluginConfiguration(plugin)
	if err != nil {
		return nil, err
	}
	return snapshot.Configuration, nil
}

func compileSeedancePluginConfiguration(plugin *TaskPlugin) (*SeedancePluginConfiguration, error) {
	loaded, info, err := jsplugin.CompileSeedanceExtension(string(plugin.Source), jsplugin.Options{}, jsplugin.SeedanceHostContract())
	if err != nil {
		return nil, fmt.Errorf("Seedance plugin configuration cannot be compiled: %s", jsplugin.SeedanceCompilationDiagnostic(err))
	}
	if loaded.Meta.Key != plugin.Key || loaded.Meta.Version != plugin.Version || loaded.Meta.APIVersion != plugin.APIVersion {
		return nil, errors.New("Seedance plugin identity does not match its stored artifact")
	}
	return &SeedancePluginConfiguration{
		Version:       plugin.Version,
		Configuration: info.Configuration,
		draftEnabled:  plugin.Enabled && loaded.Engine.HasExport(jsplugin.ModelArkDraftExport),
	}, nil
}

// Validate promotion before the existing publication transaction changes the
// active row. It lists only administrator-visible Channel IDs; no credentials,
// connections, model identities or Provider error bodies enter the error.
func validateSeedancePluginConfigurationActivation(tx *gorm.DB, target *TaskPlugin) error {
	if target.Key != jsplugin.SeedancePluginKey {
		return nil
	}
	var current TaskPlugin
	err := lockForUpdate(tx).Where(&TaskPlugin{Key: target.Key, Active: true}).First(&current).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	// v1 has no configuration contract. Its existing release and history paths
	// are unchanged until configuration publication is actually introduced.
	if target.APIVersion < jsplugin.SeedanceConfigurationAPIVersion && current.APIVersion < jsplugin.SeedanceConfigurationAPIVersion {
		return nil
	}
	configuration, err := seedanceConfigurationForArtifact(target)
	if err != nil {
		return err
	}
	var previous *jsplugin.SeedanceChannelConfiguration
	if current.APIVersion >= jsplugin.SeedanceConfigurationAPIVersion && current.Version != target.Version {
		previous, err = seedanceConfigurationForArtifact(&current)
		if err != nil {
			return err
		}
	}
	var channels []Channel
	if err = tx.Where("type = ?", constant.ChannelTypeSeedanceLink).Order("id").Find(&channels).Error; err != nil {
		return err
	}
	affected := make([]int, 0)
	var missing []string
	for i := range channels {
		settings, err := seedanceChannelConfigurationValues(&channels[i])
		if err != nil {
			return err
		}
		if channels[i].Status == common.ChannelStatusManuallyDisabled &&
			settings.VideoUpstreamProtocol == string(dto.VideoUpstreamProtocolModelArkV3Compatible) &&
			(configuration == nil || !slices.ContainsFunc(configuration.Videos, func(v jsplugin.SeedanceVideoConfiguration) bool {
				return v.Protocol == string(settings.VideoUpstreamProtocol)
			})) {
			continue
		}
		migrated := false
		for _, protocol := range jsplugin.SeedanceHostContract().Protocols {
			if protocol.Name == string(settings.VideoUpstreamProtocol) {
				migrated = true
				break
			}
		}
		if !migrated {
			continue
		}
		if err := migrateJDAssetProtocol(tx, &channels[i], settings, configuration); err != nil {
			return err
		}
		if previous != nil && configuration.VideoImageAssetProtocol(settings.VideoUpstreamProtocol) != "" && previous.VideoImageAssetProtocol(settings.VideoUpstreamProtocol) == "" && strings.TrimSpace(settings.AssetProvider) != "" && settings.AssetMinURLTTLSeconds > 0 {
			binding, err := getChannelDefaultAssetGroup(tx, channels[i].Id)
			if err != nil {
				return err
			}
			if binding == nil || strings.TrimSpace(binding.ProviderGroupID) == "" {
				affected = append(affected, channels[i].Id)
				missing = append(missing, fmt.Sprintf("%d [default_asset_group]", channels[i].Id))
				continue
			}
		}
		if configuration == nil || validateSeedanceChannelConfiguration(tx, &channels[i], configuration) != nil {
			affected = append(affected, channels[i].Id)
			if configuration.VideoImageAssetProtocol(settings.VideoUpstreamProtocol) != "" {
				// Only report field names. Never interpolate customer configuration values.
				var fields []string
				channel := &channels[i]
				if strings.TrimSpace(settings.AssetProvider) == "" && settings.AssetUpstreamProtocol != string(dto.AssetUpstreamProtocolJDCloudRY) {
					fields = append(fields, "asset_provider")
				}
				if settings.AssetMinURLTTLSeconds <= 0 {
					fields = append(fields, "asset_min_url_ttl_seconds")
				}
				if channel.ChannelInfo.IsMultiKey || len(channel.GetKeys()) != 1 || strings.TrimSpace(channel.Key) == "" {
					fields = append(fields, "single_key")
				}
				if dto.ValidateVideoUpstreamURL(channel.GetBaseURL(), "/create", "/tasks/{task_id}") != nil {
					fields = append(fields, "base_url")
				}
				if len(fields) > 0 {
					missing = append(missing, fmt.Sprintf("%d [%s]", channel.Id, strings.Join(fields, ", ")))
				}
			}
		}
	}
	if len(affected) != 0 {
		if len(missing) > 0 {
			return fmt.Errorf("Seedance plugin configuration is incompatible with channels %v; check %s", affected, strings.Join(missing, ", "))
		}
		return fmt.Errorf("Seedance plugin configuration is incompatible with channels %v", affected)
	}
	return nil
}

func validateSeedanceChannelConfiguration(tx *gorm.DB, channel *Channel, configuration *jsplugin.SeedanceChannelConfiguration) error {
	settings, err := seedanceChannelConfigurationValues(channel)
	if err != nil {
		return err
	}
	providerModels := make([]string, 0)
	for _, customerModel := range channel.GetModels() {
		providerModel, err := mappedCustomerModel(channel, strings.TrimSpace(customerModel))
		if err != nil {
			return err
		}
		if configuration.AllowsJDReferencePair(settings.VideoUpstreamProtocol) && providerModel == "sdan-2.5-tdapi" && strings.TrimSpace(settings.AssetProvider) != "tdapi" {
			return fmt.Errorf("model_mapping for %q requires JD Cloud asset provider tdapi", customerModel)
		}
		providerModels = append(providerModels, providerModel)
	}
	assetProtocol := string(settings.AssetUpstreamProtocol)
	if assetProtocol == "" {
		assetProtocol = "none"
	}
	imageProtocol := configuration.VideoImageAssetProtocol(settings.VideoUpstreamProtocol)
	if (assetProtocol == string(dto.AssetUpstreamProtocolJDCloud) || imageProtocol == string(dto.AssetUpstreamProtocolJDCloud)) && strings.TrimSpace(settings.AssetProvider) == "" {
		return errors.New("JD Cloud asset provider is required")
	}
	if imageProtocol != "" {
		if channel.ChannelInfo.IsMultiKey || len(channel.GetKeys()) != 1 || strings.TrimSpace(channel.Key) == "" {
			return errors.New("video image preparation requires one channel credential")
		}
		if err := dto.ValidateVideoUpstreamURL(channel.GetBaseURL(), "/create", "/tasks/{task_id}"); err != nil {
			return err
		}
	}
	if err = configuration.ValidateChannel(string(settings.VideoUpstreamProtocol), assetProtocol, providerModels,
		settings.AssetProviderProject, settings.AssetRegion, settings.AssetMinURLTTLSeconds); err != nil {
		return err
	}
	declaration := configuration.Asset(assetProtocol)
	if declaration == nil {
		return errors.New("asset protocol is absent from the selected plugin version")
	}
	if _, err := declaration.EffectiveAsset(settings.AssetProvider, settings.AssetVerificationMode); err != nil {
		return err
	}
	if declaration.Credential == "asset_key_pair" && (channel.SeedanceSave == nil || channel.SeedanceSave.Credential == nil) {
		credential, err := getChannelAssetCredential(tx, channel.Id)
		if err != nil {
			return err
		}
		if credential == nil || strings.TrimSpace(credential.AccessKeyID) == "" || strings.TrimSpace(credential.SecretAccessKey) == "" {
			return errors.New("separate asset credential is not configured")
		}
	}
	return nil
}

// Revalidate a Channel in the same write transaction as its persisted values.
// The declaration has no default-write behavior. v1 channels retain their
// existing rules; only a published v2 definition becomes configuration owner.
func validateSeedancePublishedChannelConfiguration(tx *gorm.DB, channel *Channel) error {
	if channel == nil || channel.Type != constant.ChannelTypeSeedanceLink {
		return nil
	}
	if tx == nil {
		tx = DB
	}
	settings, err := seedanceChannelConfigurationValues(channel)
	if err != nil {
		return err
	}
	protocols := jsplugin.SeedanceHostContract().Protocols
	if !slices.ContainsFunc(protocols, func(protocol jsplugin.SeedanceExtensionProtocol) bool {
		return protocol.Name == string(settings.VideoUpstreamProtocol)
	}) {
		return nil
	}
	if err := lockSeedancePluginConfiguration(tx, jsplugin.SeedancePluginKey); err != nil {
		return err
	}
	var active TaskPlugin
	if err := lockForUpdate(tx).Where(&TaskPlugin{Key: jsplugin.SeedancePluginKey, Active: true}).First(&active).Error; err != nil {
		return err
	}
	if (channel.SeedanceSave != nil && channel.SeedanceSave.Version != active.Version) || channel.SeedancePluginVersion != "" && channel.SeedancePluginVersion != active.Version {
		return errors.New("Seedance plugin configuration changed; reload the channel form")
	}
	if active.APIVersion < jsplugin.SeedanceConfigurationAPIVersion {
		if settings.VideoUpstreamProtocol == string(dto.VideoUpstreamProtocolModelArkV3Compatible) {
			return errors.New("compatible ModelArk protocol is unavailable in the active plugin")
		}

		if settings.AssetVerificationMode.Enabled() {
			return errors.New("active plugin does not declare asset verification modes")
		}
		return nil
	}
	configuration, err := seedanceConfigurationForArtifact(&active)
	if err != nil {
		return err
	}
	return validateSeedanceChannelConfiguration(tx, channel, configuration)
}

func setSeedancePluginConfigurationEnabled(key string, enabled bool) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := lockSeedancePluginConfiguration(tx, key); err != nil {
			return err
		}
		var active TaskPlugin
		if err := lockForUpdate(tx).Where(&TaskPlugin{Key: key, Active: true}).First(&active).Error; err != nil {
			return err
		}
		if enabled {
			if err := validateSeedancePluginConfigurationActivation(tx, &active); err != nil {
				return err
			}
		}
		return tx.Model(&active).Update("enabled", enabled).Error
	})
}

func validateSeedancePluginConfigurationDeletion(tx *gorm.DB, deleted *TaskPlugin) error {
	if deleted.Key != jsplugin.SeedancePluginKey || !deleted.Active {
		return nil
	}
	var promoted TaskPlugin
	err := lockForUpdate(tx).Where(&TaskPlugin{Key: deleted.Key}).Where("id <> ?", deleted.Id).
		Order("created_at DESC, id DESC").First(&promoted).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return validateSeedancePluginConfigurationActivation(tx, &promoted)
}

// seedanceChannelConfigurationInput is a read projection of existing Channel
// fields. It adds no persistence, defaults or second configuration source.
type seedanceChannelConfigurationInput struct {
	VideoUpstreamProtocol string                       `json:"video_upstream_protocol"`
	AssetUpstreamProtocol string                       `json:"asset_upstream_protocol"`
	AssetProvider         string                       `json:"asset_provider"`
	AssetVerificationMode kitdto.AssetVerificationMode `json:"asset_verification_mode"`
	AssetProviderProject  string                       `json:"asset_provider_project"`
	AssetRegion           string                       `json:"asset_region"`
	AssetMinURLTTLSeconds int64                        `json:"asset_min_url_ttl_seconds"`
}

func seedanceChannelConfigurationValues(channel *Channel) (seedanceChannelConfigurationInput, error) {
	var values seedanceChannelConfigurationInput
	if channel == nil || strings.TrimSpace(channel.OtherSettings) == "" {
		return values, nil
	}
	err := common.UnmarshalJsonStr(channel.OtherSettings, &values)
	return values, err
}
