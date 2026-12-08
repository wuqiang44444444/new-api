package dto

// UsesImplicitModelArkTaskType reports which wire protocols leave task selection
// to the provider and have no field for an explicit ModelArk operation.
func (protocol VideoUpstreamProtocol) UsesImplicitModelArkTaskType() bool {
	switch protocol {
	case VideoUpstreamProtocolFeicaiVideosV1, VideoUpstreamProtocolSynlinkVideoV1, VideoUpstreamProtocolTokenSaveMediaTaskV1:
		return true
	default:
		return false
	}
}
