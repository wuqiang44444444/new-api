package jsplugin

import "github.com/QuantumNous/new-api/relaykit/dto"

const ModelArkDraftExport = "modelArkDraftV3"

// SeedanceModelArkDraftProtocol reports whether the registered wire protocol
// can express both sample generation and creation from an existing sample.
func SeedanceModelArkDraftProtocol(protocol dto.VideoUpstreamProtocol) bool {
	switch protocol {
	case dto.VideoUpstreamProtocolViduModelArkV3, dto.VideoUpstreamProtocolFunCloudModelArkV3,
		dto.VideoUpstreamProtocolMoxingModelArkV1, dto.VideoUpstreamProtocolModelArkV3Volcengine,
		dto.VideoUpstreamProtocolModelArkV3BytePlus, dto.VideoUpstreamProtocolNexhinaModelArkV3,
		dto.VideoUpstreamProtocolArkMediaV1, dto.VideoUpstreamProtocolJDCloudModelArkV3:
		return true
	default:
		return false
	}
}
