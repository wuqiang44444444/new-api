package model

import (
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/pkg/publicmodel"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

func seedancePublicModelAPIFromPlugin(snapshot *SeedancePluginConfiguration, modelName string, protocol dto.VideoUpstreamProtocol, providerModel string, allowServiceTier bool, settings dto.ChannelOtherSettings, reuseScope string) (dto.PublicModelAPI, bool) {
	if snapshot != nil && snapshot.Configuration != nil {
		configuration := snapshot.Configuration
		for _, video := range configuration.Videos {
			if video.Protocol != string(protocol) {
				continue
			}
			metadata, exists := video.MetadataForModel(providerModel)
			if !exists {
				return dto.PublicModelAPI{}, false
			}
			api, ok := publicmodel.VideoAPIFromPlugin(modelName, protocol, metadata, allowServiceTier)
			if !ok {
				return dto.PublicModelAPI{}, false
			}
			if snapshot.draftEnabled && jsplugin.SeedanceModelArkDraftProtocol(protocol) {
				api.Creation.Parameters = append(api.Creation.Parameters, dto.PublicAPIParameter{Name: "draft", Type: "boolean", DefaultValue: false})
				api.Creation.ContentTypes = append(api.Creation.ContentTypes, dto.PublicVideoContentType{
					Type: "draft_task", RequiredFields: []string{"type", "draft_task.id"}, MaxItems: 1,
				})
			}
			assetProtocol := settings.AssetUpstreamProtocol
			if assetProtocol == "" || assetProtocol == dto.AssetUpstreamProtocolNone || assetProtocol == dto.AssetUpstreamProtocolFunCloudHosted {
				hosted := publicHostedAssetAPI(modelName)
				return dto.PublicModelAPI{Video: api, Assets: &hosted}, true
			}
			assetDeclaration := configuration.Asset(string(assetProtocol))
			if assetDeclaration == nil {
				return dto.PublicModelAPI{}, false
			}
			effective, err := assetDeclaration.EffectiveAsset(settings.AssetProvider, settings.AssetVerificationMode)
			if err != nil {
				return dto.PublicModelAPI{}, false
			}
			assets := seedancePublicAssetAPIWithDeclaration(modelName, assetProtocol, settings.AssetMinURLTTLSeconds, reuseScope, effective)
			hosted := publicHostedAssetAPI(modelName)
			return dto.PublicModelAPI{Video: api, Assets: &hosted, UpstreamAssets: &assets}, true
		}
	}
	return dto.PublicModelAPI{}, false
}
