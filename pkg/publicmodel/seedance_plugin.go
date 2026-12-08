package publicmodel

import (
	"slices"

	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// VideoAPIFromPlugin projects only host-defined northbound fields. Provider
// names, configuration and model IDs cannot escape through this projection.
func VideoAPIFromPlugin(customerModel string, protocol dto.VideoUpstreamProtocol, metadata jsplugin.SeedanceVideoModelMetadata, allowServiceTier bool) (*dto.PublicVideoAPI, bool) {
	spec := videoSpec{
		minDuration:         metadata.MinDuration,
		maxDuration:         metadata.MaxDuration,
		intelligentDuration: metadata.IntelligentDuration,
		durationRequired:    metadata.DurationRequired,
		resolutions:         metadata.Resolutions,
		resolutionRequired:  metadata.ResolutionRequired,
		freeResolution:      metadata.FreeResolution,
		ratios:              metadata.Ratios,
		ratioRequired:       metadata.RatioRequired,
		maxImages:           metadata.MaxImages,
		maxVideos:           metadata.MaxVideos,
		minImages:           metadata.MinImages,
		maxAudios:           metadata.MaxAudios,
		allowVideos:         metadata.AllowVideos,
		allowAudios:         metadata.AllowAudios,
		allowGenerateAudio:  metadata.AllowGenerateAudio,
		allowWatermark:      metadata.AllowWatermark,
		allowSeed:           metadata.AllowSeed,
		allowCameraFixed:    metadata.AllowCameraFixed,
		outputFormats:       metadata.OutputFormats,
		fullModelArk:        metadata.FullModelArk,

		suggestedResolutions: metadata.SuggestedResolutions,
		omitOutputFormat:     metadata.OmitOutputFormat,
	}
	api, ok := modelArkVideoAPI(customerModel, "", spec, allowServiceTier)
	if !ok {
		return nil, false
	}
	for i := range api.Creation.Parameters {
		parameter := &api.Creation.Parameters[i]
		if parameter.Name == "duration" && metadata.OmitDurationMaximum {
			parameter.Maximum = nil
		}
		if parameter.Name == "generate_audio" && metadata.PublishGenerateAudioDefault {
			parameter.DefaultValue = metadata.DefaultGenerateAudio
		}
	}
	for _, parameter := range fullModelArkParameters(false) {
		if slices.Contains(metadata.ModelArkFields, parameter.Name) {
			api.Creation.Parameters = append(api.Creation.Parameters, parameter)
		}
	}
	if len(metadata.OmniReferenceTaskTypes) > 0 {
		var values []string
		for _, name := range []string{"auto", "reference", "edit", "extend"} {
			if _, ok := metadata.OmniReferenceTaskTypes[name]; ok {
				values = append(values, name)
			}
		}
		api.Creation.Parameters = append(api.Creation.Parameters, stringEnumParameter("omni_reference_task_type", false, values))
	}
	if protocol == dto.VideoUpstreamProtocolJDCloudModelArkV3 {
		api.Creation.Parameters = append(api.Creation.Parameters, dto.PublicAPIParameter{Name: "bitrate_mode", Type: "any"})
	}
	if protocol == dto.VideoUpstreamProtocolViduModelArkV3 {
		api.DocumentationPath = "/docs/api-reference/videos/seedance-v"
		for i := range api.Creation.Parameters {
			parameter := &api.Creation.Parameters[i]
			switch parameter.Name {
			case "content", "tools":
				parameter.ItemType = "object"
			case "ratio":
				parameter.DefaultValue = "adaptive"
			case "execution_expires_after":
				parameter.DefaultValue = 172800
			case "watermark", "return_last_frame":
				parameter.DefaultValue = false
			case "safety_identifier":
				parameter.MaxLength = intPointer(64)
			}
		}
		api.Creation.Parameters = append(api.Creation.Parameters,
			stringEnumParameter("tools[].type", true, []string{"web_search"}),
		)
	}
	if metadata.AllowReturnLastFrame {
		api.Creation.Parameters = append(api.Creation.Parameters, dto.PublicAPIParameter{Name: "return_last_frame", Type: "boolean"})
	}
	if metadata.AllowPriority {
		api.Creation.Parameters = append(api.Creation.Parameters, integerRangeParameter("priority", false, 0, 9))
	}
	if metadata.DeleteVideo != nil {
		for i := range api.Operations {
			if api.Operations[i].Operation == "delete_video" {
				api.Operations[i].Supported = *metadata.DeleteVideo
			}
		}
	}
	return api, true
}
