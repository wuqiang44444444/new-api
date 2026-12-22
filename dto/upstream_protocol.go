package dto

import kitdto "github.com/QuantumNous/new-api/relaykit/dto"

type VideoUpstreamProtocol = kitdto.VideoUpstreamProtocol
type AssetUpstreamProtocol = kitdto.AssetUpstreamProtocol
type GeneralAssetGroupPolicy = kitdto.GeneralAssetGroupPolicy
type MoxingVideoModelContract = kitdto.MoxingVideoModelContract

var (
	MoxingVideoModelContracts   = kitdto.MoxingVideoModelContracts
	MoxingVideoModelContractFor = kitdto.MoxingVideoModelContractFor
)

const (
	VideoUpstreamProtocolViduModelArkV3       = kitdto.VideoUpstreamProtocolViduModelArkV3
	VideoUpstreamProtocolSynlinkVideoV1       = kitdto.VideoUpstreamProtocolSynlinkVideoV1
	VideoUpstreamProtocolFunCloudModelArkV3   = kitdto.VideoUpstreamProtocolFunCloudModelArkV3
	VideoUpstreamProtocolNexhinaModelArkV3    = kitdto.VideoUpstreamProtocolNexhinaModelArkV3
	VideoUpstreamProtocolJDCloudModelArkV3    = kitdto.VideoUpstreamProtocolJDCloudModelArkV3
	VideoUpstreamProtocolModelArkV3Volcengine = kitdto.VideoUpstreamProtocolModelArkV3Volcengine
	VideoUpstreamProtocolModelArkV3Compatible = kitdto.VideoUpstreamProtocolModelArkV3Compatible
	VideoUpstreamProtocolModelArkV3BytePlus   = kitdto.VideoUpstreamProtocolModelArkV3BytePlus
	VideoUpstreamProtocolModelArkV3CMCC       = kitdto.VideoUpstreamProtocolModelArkV3CMCC
	VideoUpstreamProtocolTokenSaveMediaTaskV1 = kitdto.VideoUpstreamProtocolTokenSaveMediaTaskV1
	VideoUpstreamProtocolMoxingModelArkV1     = kitdto.VideoUpstreamProtocolMoxingModelArkV1
	VideoUpstreamProtocolMoxingMediaTaskV1    = kitdto.VideoUpstreamProtocolMoxingMediaTaskV1
	VideoUpstreamProtocolArkMediaV1           = kitdto.VideoUpstreamProtocolArkMediaV1
	VideoUpstreamProtocolFeicaiVideosV1       = kitdto.VideoUpstreamProtocolFeicaiVideosV1
	VideoUpstreamProtocolFunCloudSeedance     = kitdto.VideoUpstreamProtocolFunCloudSeedance

	AssetUpstreamProtocolNone               = kitdto.AssetUpstreamProtocolNone
	AssetUpstreamProtocolVolcengineAction   = kitdto.AssetUpstreamProtocolVolcengineAction
	AssetUpstreamProtocolBytePlusAction     = kitdto.AssetUpstreamProtocolBytePlusAction
	AssetUpstreamProtocolJDCloud            = kitdto.AssetUpstreamProtocolJDCloud
	AssetUpstreamProtocolJDCloudRY          = kitdto.AssetUpstreamProtocolJDCloudRY
	AssetUpstreamProtocolNexhinaArkV1       = kitdto.AssetUpstreamProtocolNexhinaArkV1
	AssetUpstreamProtocolArkAssetsV1        = kitdto.AssetUpstreamProtocolArkAssetsV1
	AssetUpstreamProtocolTokenSaveAssetsV1  = kitdto.AssetUpstreamProtocolTokenSaveAssetsV1
	AssetUpstreamProtocolMoxingVolcAssetsV1 = kitdto.AssetUpstreamProtocolMoxingVolcAssetsV1
	AssetUpstreamProtocolFunCloudMaterial   = kitdto.AssetUpstreamProtocolFunCloudMaterial
	AssetUpstreamProtocolFunCloudHosted     = kitdto.AssetUpstreamProtocolFunCloudHosted
	AssetUpstreamProtocolCMCCAICCV2         = kitdto.AssetUpstreamProtocolCMCCAICCV2

	GeneralAssetGroupPolicyNone            = kitdto.GeneralAssetGroupPolicyNone
	GeneralAssetGroupPolicyHosted          = kitdto.GeneralAssetGroupPolicyHosted
	GeneralAssetGroupPolicyDefaultFallback = kitdto.GeneralAssetGroupPolicyDefaultFallback
)

var ValidateVideoUpstreamProtocol = kitdto.ValidateVideoUpstreamProtocol
var ValidateAssetUpstreamProtocol = kitdto.ValidateAssetUpstreamProtocol
