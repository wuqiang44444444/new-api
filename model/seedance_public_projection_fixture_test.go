package model

import (
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/plugins"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

func seedancePublicModelAPI(name string, video dto.VideoUpstreamProtocol, provider string, tier bool, asset dto.AssetUpstreamProtocol, ttl int64, scope string) (dto.PublicModelAPI, bool) {
	loaded, info, err := jsplugin.CompileSeedanceExtension(plugins.SeedanceSource(), jsplugin.Options{}, jsplugin.SeedanceHostContract())
	if err != nil {
		panic(err)
	}
	snapshot := &SeedancePluginConfiguration{Configuration: info.Configuration, draftEnabled: loaded.Engine.HasExport(jsplugin.ModelArkDraftExport)}
	return seedancePublicModelAPIFromPlugin(snapshot, name, video, provider, tier, dto.ChannelOtherSettings{AssetUpstreamProtocol: asset, AssetMinURLTTLSeconds: ttl}, scope)
}
func seedancePublicAssetAPI(name string, protocol dto.AssetUpstreamProtocol, ttl int64, scope string) dto.PublicUpstreamAssetAPI {
	_, info, err := jsplugin.CompileSeedanceExtension(plugins.SeedanceSource(), jsplugin.Options{}, jsplugin.SeedanceHostContract())
	if err != nil {
		panic(err)
	}
	return seedancePublicAssetAPIWithDeclaration(name, protocol, ttl, scope, info.Configuration.Asset(string(protocol)))
}
