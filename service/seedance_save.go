package service

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/pkg/seedanceplugin"
	"github.com/QuantumNous/new-api/plugins"
	assetadapter "github.com/QuantumNous/new-api/relay/channel/task/seedance/assets"
	"gorm.io/gorm"
)

var ErrSeedanceOperate = errors.New("channel operation permission required")
var ErrSeedanceCredentials = errors.New("provide fresh credentials for the new Seedance destination")

// PrepareSeedanceSave runs before the channel write transaction. A returned
// receipt identifies a committed request, not permission for a second write.
func PrepareSeedanceSave(ctx context.Context, ch, original *model.Channel, input *dto.ChannelAssetCredentialInput, unchanged, replace bool, operation, fingerprint, expectedRevision string, canOperate func() bool) (int, error) {
	candidate := *ch
	candidate.Keys = nil
	credential, err := model.NormalizeChannelAssetCredential(input)
	if err != nil {
		return 0, err
	}
	p := &model.SeedanceSave{Credential: credential}
	p.Receipt = model.SeedanceSaveReceipt{Operation: operation, Fingerprint: fingerprint}
	if id, err := p.Result(); err != nil || id != 0 {
		return id, err
	}
	if original != nil {
		if expectedRevision != "" && expectedRevision != original.SeedanceSaveRevision() {
			return 0, model.ErrSeedanceSaveConflict
		}
		if candidate.Type == 0 {
			candidate.Type = original.Type
		}
		if candidate.Type != original.Type || unchanged && replace {
			return 0, model.ErrSeedanceSaveConflict
		}
		if candidate.BaseURL == nil {
			candidate.BaseURL = original.BaseURL
		}
		if candidate.ModelMapping == nil {
			candidate.ModelMapping = original.ModelMapping
		}
		if candidate.Models == "" {
			candidate.Models = original.Models
		}
		if candidate.OtherSettings == "" {
			candidate.OtherSettings = original.OtherSettings
		}
		if candidate.Group == "" {
			candidate.Group = original.Group
		}
		if candidate.Name == "" {
			candidate.Name = original.Name
		}
		if candidate.Setting == nil {
			candidate.Setting = original.Setting
		}
		if candidate.Status == 0 {
			candidate.Status = original.Status
		}
		if candidate.GetBaseURL() != original.GetBaseURL() || candidate.GetOtherSettings().VideoUpstreamProtocol != original.GetOtherSettings().VideoUpstreamProtocol {
			if strings.TrimSpace(candidate.Key) == "" || candidate.Key == original.Key {
				return 0, ErrSeedanceCredentials
			}
		}
		if candidate.Key == "" {
			candidate.Key = original.Key
		}
		if replace && credential == nil && candidate.Key == original.Key {
			changes, err := model.ChannelAssetTenantBoundaryChanges(original, &candidate)
			if err != nil {
				return 0, err
			}
			replace = len(changes) > 0
		}
	}
	settings := candidate.GetOtherSettings()
	entry, err := seedanceplugin.Default.ManagementEntry(settings.VideoUpstreamProtocol)
	if err != nil || entry.Info.Configuration == nil {
		return 0, ErrAssetLibraryUnavailable
	}
	p.Version = entry.Plugin.Meta.Version
	candidate.SeedanceSave = p
	if err := candidate.ValidateSettings(); err != nil {
		return 0, err
	}
	config := entry.Info.Configuration
	protocol := model.SeedanceGroupProtocol(config, settings)
	// The editor permits staging the JD image settings before activation.
	// Use the bundled management hook only for this explicitly staged group.
	if protocol == "" && settings.VideoUpstreamProtocol == dto.VideoUpstreamProtocolJDCloudModelArkV3 && settings.AssetProvider != "" && settings.AssetMinURLTTLSeconds > 0 {
		preview, err := model.GetSeedanceChannelEditorConfiguration()
		if err != nil {
			return 0, ErrAssetLibraryUnavailable
		}
		if pending := preview.PendingImageAssets[string(settings.VideoUpstreamProtocol)]; pending != nil && preview.Version == p.Version {
			plugin, info, err := jsplugin.CompileSeedanceExtension(plugins.SeedanceSource(), jsplugin.Options{}, jsplugin.SeedanceHostContract())
			if err != nil || plugin.Meta.Version != preview.PendingVersion || info.Configuration == nil {
				return 0, ErrAssetLibraryUnavailable
			}
			entry = &seedanceplugin.CompiledVersion{Plugin: plugin, Info: info}
			config = info.Configuration
			protocol = pending.Protocol
			p.PendingConfiguration = config
		}
	}
	decl := config.Asset(protocol)
	var assetKey string
	if decl != nil && decl.Credential == "asset_key_pair" {
		if original != nil && (candidate.GetBaseURL() != original.GetBaseURL() || original.GetOtherSettings().AssetUpstreamProtocol != settings.AssetUpstreamProtocol || original.GetOtherSettings().VideoUpstreamProtocol != settings.VideoUpstreamProtocol) && credential == nil {
			return 0, ErrSeedanceCredentials
		}
		if credential == nil {
			credential, err = model.GetChannelAssetCredential(candidate.Id)
			if err != nil || credential == nil {
				return 0, ErrSeedanceCredentials
			}
		}
		assetKey = credential.AccessKeyID + "|" + credential.SecretAccessKey
		p.ResolvedCredential = credential
	}
	if protocol != "" && decl == nil {
		return 0, ErrAssetLibraryUnavailable
	}
	prepare := func(db *gorm.DB) error {
		if err := candidate.PreflightSeedanceSave(db, original, unchanged, replace, assetKey); err != nil {
			return err
		}
		ch.SeedanceSave = p
		if protocol == "" || p.GroupID != "" {
			return nil
		}
		if !canOperate() {
			return ErrSeedanceOperate
		}
		p.Authorize = canOperate
		settings.AssetUpstreamProtocol = dto.AssetUpstreamProtocol(protocol)
		adapter, err := seedanceAssetAdapterForEntry(&candidate, settings, entry, 0, "", nil)
		if err != nil {
			return err
		}
		group, ok := adapter.(*assetadapter.PluginAssetAdapter)
		if !ok {
			return ErrAssetLibraryUnavailable
		}
		// A pending POST blocks other credentials on the same endpoint.
		// Only the matching credential and tenant epoch may recover a result.
		endpoint := strings.TrimRight(candidate.GetBaseURL(), "/")
		if parsed, err := url.Parse(endpoint); err == nil && parsed.Hostname() != "" {
			endpoint = strings.ToLower(parsed.Hostname())
		}
		if decl.Credential == "asset_key_pair" {
			endpoint = ""
		}
		target := model.SeedanceDigest(endpoint, protocol, strings.TrimSpace(settings.AssetProvider), strings.TrimSpace(settings.AssetProviderProject), strings.TrimSpace(settings.AssetRegion), DefaultAssetGroupName)
		proof := model.ChannelAlertRevisionWithAssetKey(&model.Channel{Type: candidate.Type, Key: candidate.Key, BaseURL: candidate.BaseURL}, assetKey)

		return model.WithDefaultGroupTargetLock(ctx, db, target, func(db *gorm.DB) error {
			if id, err := findDefaultAssetGroup(ctx, &candidate, group); err != nil || id != "" {
				p.GroupID = id
				if err == nil {
					return p.ConfirmFound(db, target, proof, id)
				}
				return err
			}
			id, err := p.Claim(db, target, proof)
			if err != nil {
				return err
			}
			if id != "" {
				if group.CanSearchGroups() {
					result, err := group.GetGroup(ctx, id)
					if err != nil || result.ResourceID != id || (result.Name != "" && result.Name != DefaultAssetGroupName) {
						return model.ErrSeedanceGroupUnconfirmed
					}
				}
				p.GroupID = id
				return nil
			}
			result, err := group.CreateManagementGroup(ctx, DefaultAssetGroupName)
			id = result.ResourceID
			if errors.Is(err, assetadapter.ErrGroupExists) {
				id, err = findDefaultAssetGroup(ctx, &candidate, group)
			} else if group.IsDefinitiveManagementGroupRejection(err) {
				if releaseErr := p.CompleteDispatch(db, target, "", true); releaseErr != nil {
					return releaseErr
				}
				return ErrAssetUpstreamError
			}
			if err != nil || strings.TrimSpace(id) == "" {
				common.SysError("default asset group creation needs verification: " + operation)
				return model.ErrSeedanceGroupUnconfirmed
			}
			if err := p.CompleteDispatch(db, target, id, false); err != nil {
				common.SysError("default group confirmation failed: " + operation)
				return err
			}
			p.GroupID = id
			return nil
		})

	}
	if original != nil && protocol != "" {
		return 0, original.WithDefaultGroupLock(ctx, prepare)
	}
	return 0, prepare(model.DB.WithContext(ctx))
}
