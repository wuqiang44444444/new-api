package model

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/asset_setting"
)

type SeedancePublicModel struct {
	videoProtocol dto.VideoUpstreamProtocol
	ModelName     string
	Enabled       bool
	Groups        []string
	API           dto.PublicModelAPI
}

func GetConfiguredSeedancePublicModels() ([]SeedancePublicModel, error) {
	var channels []Channel
	if err := DB.Where("type = ?", constant.ChannelTypeSeedanceLink).Order("id").Find(&channels).Error; err != nil {
		return nil, err
	}
	assetChannelIDs := make([]int, 0, len(channels))
	currentChannels := channels[:0]
	for i := range channels {
		settings, err := parsedChannelOtherSettings(&channels[i])
		if err != nil {
			return nil, err
		}
		// Retired protocols remain on historical channels for task lifecycle
		// handling, but have no public creation contract to project.
		if settings.VideoUpstreamProtocol.IsValid() && dto.ValidateVideoUpstreamProtocol(settings.VideoUpstreamProtocol) != nil {
			continue
		}
		currentChannels = append(currentChannels, channels[i])
		if settings.AssetUpstreamProtocol != "" && settings.AssetUpstreamProtocol != dto.AssetUpstreamProtocolNone {
			assetChannelIDs = append(assetChannelIDs, channels[i].Id)
		}
	}
	channels = currentChannels
	reuseScopes, err := loadChannelAssetReuseScopes(DB, assetChannelIDs)
	if err != nil {
		return nil, err
	}

	var pluginConfiguration *jsplugin.SeedanceChannelConfiguration
	pluginUnavailable := false
	for _, channel := range channels {
		migrated := false
		for _, protocol := range jsplugin.SeedanceHostContract().Protocols {
			if protocol.Name == string(channel.GetOtherSettings().VideoUpstreamProtocol) {
				migrated = true
				break
			}
		}
		if migrated {
			published, err := GetSeedancePluginConfiguration()
			if err != nil {
				pluginUnavailable = true
				common.SysError("Seedance plugin declaration is unavailable for model projection")
				break
			}
			pluginConfiguration = published.Configuration
			break
		}
	}
	models := make([]SeedancePublicModel, 0)
	modelIndex := make(map[string]int)
	for i := range channels {
		settings := channels[i].GetOtherSettings()
		if pluginUnavailable {
			migrated := false
			for _, protocol := range jsplugin.SeedanceHostContract().Protocols {
				if protocol.Name == string(settings.VideoUpstreamProtocol) {
					migrated = true
					break
				}
			}
			if migrated {
				continue
			}
		}
		reuseScope := reuseScopes[channels[i].Id]
		if settings.AssetUpstreamProtocol != "" && settings.AssetUpstreamProtocol != dto.AssetUpstreamProtocolNone && reuseScope == "" {
			common.SysError("Seedance asset reuse scope is unavailable for channel")
		}
		for _, modelName := range channels[i].GetModels() {
			modelName = strings.TrimSpace(modelName)
			if modelName == "" {
				continue
			}
			providerModel, err := mappedCustomerModel(&channels[i], modelName)
			if err != nil {
				return nil, fmt.Errorf("resolve Seedance customer model contract: %w", err)
			}
			api, ok := seedancePublicModelAPIFromPlugin(
				pluginConfiguration,
				modelName,
				settings.VideoUpstreamProtocol,
				providerModel,
				settings.AllowServiceTier,
				settings,
				reuseScope,
			)
			if !ok {
				common.SysError("Seedance model has no published parameter declaration")
				continue
			}
			candidate := SeedancePublicModel{
				ModelName: modelName,
				Enabled:   channels[i].Status == common.ChannelStatusEnabled,
				Groups:    normalizedPublicModelGroups(channels[i].GetGroups()),
				API:       api,
			}
			if index, exists := modelIndex[modelName]; exists {
				models[index].Groups = mergePublicModelGroups(models[index].Groups, candidate.Groups)
				if candidate.Enabled && !models[index].Enabled {
					models[index].Enabled = true
					models[index].API = candidate.API
				}
				continue
			}
			modelIndex[modelName] = len(models)
			models = append(models, candidate)
		}
	}
	return models, nil
}

func normalizedPublicModelGroups(groups []string) []string {
	result := make([]string, 0, len(groups))
	seen := make(map[string]struct{}, len(groups))
	for _, group := range groups {
		group = strings.TrimSpace(group)
		if group == "" {
			continue
		}
		if _, exists := seen[group]; exists {
			continue
		}
		seen[group] = struct{}{}
		result = append(result, group)
	}
	return result
}

func mergePublicModelGroups(existing, additional []string) []string {
	seen := make(map[string]struct{}, len(existing)+len(additional))
	for _, group := range existing {
		seen[group] = struct{}{}
	}
	for _, group := range additional {
		if _, exists := seen[group]; exists {
			continue
		}
		seen[group] = struct{}{}
		existing = append(existing, group)
	}
	return existing
}

// hostedPlatformReuseScope is published for the FunCloud hosted path. Hosted
// assets are scoped by platform user instead of an upstream asset tenant, so
// the value intentionally does not derive from the Channel identity.
const hostedPlatformReuseScope = "platform_hosted_user"

func publicHostedAssetAPI(modelName string) dto.PublicAssetAPI {
	hostedMedia := dto.PlatformHostedAssetMedia()
	media := make([]dto.PublicAssetMedia, 0, len(hostedMedia))
	for _, item := range hostedMedia {
		media = append(media, dto.PublicAssetMedia{Kind: AssetKindGeneral, MediaType: item.MediaType, AssetGroupRequirement: dto.PublicAssetGroupOptional})
	}
	return dto.PublicAssetAPI{
		Supported: true, DocumentationPath: "/docs/api-reference/assets", ManagementMode: "platform_hosted",
		RequiresModel: true, ReferenceFormat: "asset://{asset_id}", ReuseScope: hostedPlatformReuseScope, Media: media,
		Operations: []dto.PublicAPIOperation{
			publicAPIOperation("create_asset", http.MethodPost, "/v1/assets", true),
			publicAPIOperation("list_assets", http.MethodGet, "/v1/assets?model={model}", true),
			publicAPIOperation("get_asset", http.MethodGet, "/v1/assets/{asset_id}?model={model}", true),
			publicAPIOperation("update_asset", http.MethodPatch, "/v1/assets/{asset_id}", false),
			publicAPIOperation("delete_asset", http.MethodDelete, "/v1/assets/{asset_id}?model={model}", true),
			publicAPIOperation("create_asset_group", http.MethodPost, "/v1/asset-groups", true),
			publicAPIOperation("list_asset_groups", http.MethodGet, "/v1/asset-groups?model={model}", true),
			publicAPIOperation("get_asset_group", http.MethodGet, "/v1/asset-groups/{group_id}?model={model}", true),
		},
		Creation: &dto.PublicAssetCreation{
			Method: http.MethodPost, Path: "/v1/assets", ContentType: "application/json",
			RequiredFields:    []string{"name", "asset_kind", "media_type", "model", "source.type", "source.url"},
			NameMaxCharacters: dto.PublicAssetNameMaxCharacters,
			Source: dto.PublicAssetSourceContract{
				Type: "url", URLScheme: "https", PublicNetworkOnly: true, Port: 443,
				MaxURLLength: asset_setting.Current().RemoteURLMaxLength, AcceptedContentTypes: hostedMedia,
				MaxPixels: dto.PublicAssetHostedMaxPixels, MaxBytes: dto.PublicAssetFunCloudMaxBytes,
				RedirectLimit: dto.PublicAssetFunCloudRedirectLimit, ContentTypeMustMatchMedia: true,
			},
			Example: dto.PublicAssetCreateExample{
				ManagementMode: "platform_hosted", Name: "example-asset", AssetKind: AssetKindGeneral, MediaType: "image", Model: modelName,
				Source: dto.PublicAssetSourceExample{Type: "url", URL: "https://cdn.example.com/path/to/image.png"},
			},
		},
	}
}

func seedancePublicAssetAPIWithDeclaration(modelName string, protocol dto.AssetUpstreamProtocol, assetMinURLTTLSeconds int64, reuseScope string, declaration *jsplugin.SeedanceAssetConfiguration) dto.PublicUpstreamAssetAPI {

	assetCreate, assetRead, assetUpdate, assetDelete := false, false, false, false
	groupCreate, groupRead := false, false
	realPerson := false
	assetGroupRequirement := dto.PublicAssetGroupUnsupported
	media := make([]dto.PublicAssetMedia, 0)

	if declaration != nil {
		assetCreate = slices.Contains(declaration.Operations, "create_asset")
		assetRead = slices.Contains(declaration.Operations, "get_asset")
		assetUpdate = slices.Contains(declaration.Operations, "update_asset")
		assetDelete = slices.Contains(declaration.Operations, "delete_asset")
		groupCreate = slices.Contains(declaration.Operations, "create_asset_group")
		groupRead = slices.Contains(declaration.Operations, "get_asset_group")
		realPerson = slices.Contains(declaration.Operations, "get_asset_group_verification")
		if declaration.GroupPolicy == "default_fallback" || declaration.GroupPolicy == "hosted" {
			assetGroupRequirement = dto.PublicAssetGroupOptional
		}
		for _, item := range declaration.Media {
			requirement := assetGroupRequirement
			if item.Kind == AssetKindRealPerson {
				requirement = dto.PublicAssetGroupRequired
			}
			media = append(media, dto.PublicAssetMedia{Kind: item.Kind, MediaType: item.MediaType, AssetGroupRequirement: requirement})
		}
	}

	api := dto.PublicUpstreamAssetAPI{
		Supported:         declaration != nil,
		DocumentationPath: "/docs/api-reference/assets",
		ManagementMode:    "upstream_user_scoped", RequiresModel: true,
		ReferenceFormat: "asset://{opaque_upstream_asset_id}", ReuseScope: reuseScope, Media: media,
		Operations: []dto.PublicAPIOperation{
			publicAssetAction("create_asset", "CreateAsset", assetCreate),
			publicAssetAction("list_assets", "ListAssets", assetCreate),
			publicAssetAction("get_asset", "GetAsset", assetRead),
			publicAssetAction("update_asset", "UpdateAsset", assetUpdate),
			publicAssetAction("delete_asset", "DeleteAsset", assetDelete),
			publicAssetAction("create_asset_group", "CreateAssetGroup", groupCreate),
			publicAssetAction("list_asset_groups", "ListAssetGroups", groupCreate || realPerson),
			publicAssetAction("get_asset_group", "GetAssetGroup", groupRead),
			publicAssetAction("create_visual_validate_session", "CreateVisualValidateSession", realPerson),
			publicAssetAction("get_asset_group_verification", "GetVisualValidateResult", realPerson),
		},
	}
	if realPerson && declaration.Verification != nil && declaration.Verification.Redirect != "" {
		api.Verification = &dto.PublicAssetVerification{Redirect: declaration.Verification.Redirect}
	}
	if assetCreate {
		config := asset_setting.Current()
		requiredFields := []string{"Model", "Name", "AssetType", "URL"}
		path := assetActionPath("CreateAsset")
		const sampleURL = "https://cdn.example.com/path/to/image.png"
		example := dto.PublicAssetActionExample{Model: modelName, Name: "example-asset", AssetType: "Image", URL: sampleURL}
		source := dto.PublicAssetSourceContract{
			Type: "url", URLScheme: "https", PublicNetworkOnly: true, Port: 443,
			MaxURLLength: config.RemoteURLMaxLength, ExpiresAtMinRemainingSeconds: assetMinURLTTLSeconds,
		}
		if protocol == dto.AssetUpstreamProtocolFunCloudMaterial {
			source.MaxBytes = dto.PublicAssetFunCloudMaxBytes
			source.RedirectLimit = dto.PublicAssetFunCloudRedirectLimit
			source.ContentTypeMustMatchMedia = true
			source.AcceptedContentTypes = []dto.PublicAssetSourceMediaTypes{
				{MediaType: "image", ContentTypes: []string{"image/jpeg", "image/png", "image/webp", "image/bmp", "image/tiff", "image/gif"}},
				{MediaType: "video", ContentTypes: []string{"video/mp4", "video/quicktime"}},
				{MediaType: "audio", ContentTypes: []string{"audio/mpeg", "audio/wav", "audio/x-wav"}},
			}
		}
		api.Creation = &dto.AssetCreation[dto.PublicAssetActionExample]{
			Method: http.MethodPost, Path: path, ContentType: "application/json",
			RequiredFields: requiredFields, NameMaxCharacters: dto.PublicAssetNameMaxCharacters,
			Source: source, Example: example,
		}
	}
	return api
}

func publicAssetMedia(realPerson bool, generalGroupRequirement string) []dto.PublicAssetMedia {
	media := []dto.PublicAssetMedia{
		{Kind: AssetKindGeneral, MediaType: "image", AssetGroupRequirement: generalGroupRequirement},
		{Kind: AssetKindGeneral, MediaType: "video", AssetGroupRequirement: generalGroupRequirement},
		{Kind: AssetKindGeneral, MediaType: "audio", AssetGroupRequirement: generalGroupRequirement},
	}
	if realPerson {
		media = append(media, dto.PublicAssetMedia{
			Kind: AssetKindRealPerson, MediaType: "image", AssetGroupRequirement: dto.PublicAssetGroupRequired,
		})
	}
	return media
}

func publicAPIOperation(operation, method, path string, supported bool) dto.PublicAPIOperation {
	return dto.PublicAPIOperation{Operation: operation, Method: method, Path: path, Supported: supported}
}

func assetActionPath(action string) string {
	return "/?Action=" + action + "&Version=" + dto.AssetActionVersion
}

func publicAssetAction(operation, action string, supported bool) dto.PublicAPIOperation {
	return publicAPIOperation(operation, http.MethodPost, assetActionPath(action), supported)
}
