package publicmodel

import (
	"slices"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/plugins"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSeedancePluginMetadataPreservesPublishedModelArkContract(t *testing.T) {
	_, info, err := jsplugin.CompileSeedanceExtension(plugins.SeedanceSource(), jsplugin.Options{}, jsplugin.SeedanceHostContract())
	require.NoError(t, err)
	for _, video := range info.Configuration.Videos {
		if video.Protocol == string(dto.VideoUpstreamProtocolViduModelArkV3) || video.Protocol == string(dto.VideoUpstreamProtocolNexhinaModelArkV3) ||
			video.Protocol == string(dto.VideoUpstreamProtocolJDCloudModelArkV3) {
			// These protocols have no legacy projection; their contracts are tested separately.
			continue
		}
		models := append([]string(nil), video.Models...)
		if video.ModelPolicy == "configured" {
			models = append(models, "ep-explicit-customer-deployment")
		}
		for _, model := range models {
			t.Run(video.Protocol+"/"+model, func(t *testing.T) {
				spec, exists := video.ModelMetadata[model]
				if !exists {
					require.NotNil(t, video.DefaultModelMetadata)
					spec = *video.DefaultModelMetadata
				}
				expected, ok := VideoAPI("customer-model", dto.VideoUpstreamProtocol(video.Protocol), model, true)
				require.True(t, ok)
				actual, ok := VideoAPIFromPlugin("customer-model", dto.VideoUpstreamProtocol(video.Protocol), spec, true)
				require.True(t, ok)
				if video.Protocol == string(dto.VideoUpstreamProtocolSynlinkVideoV1) ||
					((video.Protocol == string(dto.VideoUpstreamProtocolModelArkV3Volcengine) || video.Protocol == string(dto.VideoUpstreamProtocolModelArkV3BytePlus)) && strings.HasSuffix(model, "-seedance-2-5-260628")) {
					// These model limits were corrected against September's official
					// specs. Preserve endpoint semantics without freezing obsolete limits.
					assert.Equal(t, expected.Operations, actual.Operations)
					assert.Equal(t, expected.Protocol, actual.Protocol)
					assert.Equal(t, expected.Creation.RequiredFields, actual.Creation.RequiredFields)
					if video.Protocol != string(dto.VideoUpstreamProtocolSynlinkVideoV1) {
						for _, parameter := range actual.Creation.Parameters {
							if parameter.Name == "resolution" {
								assert.Equal(t, []string{"480p", "720p", "1080p"}, parameter.Enum)
							}
						}
					}
				} else {
					// Compare the pre-existing fields with the legacy oracle.
					actual.Creation.Parameters = slices.DeleteFunc(actual.Creation.Parameters, func(p dto.PublicAPIParameter) bool {
						return p.Name == "omni_reference_task_type"
					})
					assert.Equal(t, expected, actual)
				}
				assert.Equal(t, "customer-model", actual.Creation.Model)
			})
		}
	}
}

func TestJDCloudPublishedContractSupportsAdministratorModelMapping(t *testing.T) {
	_, info, err := jsplugin.CompileSeedanceExtension(plugins.SeedanceSource(), jsplugin.Options{}, jsplugin.SeedanceHostContract())
	require.NoError(t, err)
	var video *jsplugin.SeedanceVideoConfiguration
	for i := range info.Configuration.Videos {
		candidate := &info.Configuration.Videos[i]
		if candidate.Protocol == string(dto.VideoUpstreamProtocolJDCloudModelArkV3) {
			video = candidate
			break
		}
	}
	require.NotNil(t, video)
	assert.Equal(t, []string{"none", string(dto.AssetUpstreamProtocolJDCloud)}, video.AssetProtocols)
	for _, tc := range []struct {
		providerModel string
		taskTypes     []string
	}{
		{providerModel: "sdan-2.5-ry", taskTypes: []string{"reference"}},
		{providerModel: "sdan-2.5-hz"},
		{providerModel: "provider-model-configured-by-admin"},
	} {
		t.Run(tc.providerModel, func(t *testing.T) {
			require.Error(t, info.Configuration.ValidateChannel(video.Protocol, "none", []string{tc.providerModel}, "", "", 0))
			require.NoError(t, info.Configuration.ValidateChannel(video.Protocol, "none", []string{tc.providerModel}, "", "", 3600))
			metadata, ok := video.MetadataForModel(tc.providerModel)
			require.True(t, ok)
			api, ok := VideoAPIFromPlugin("customer-model", dto.VideoUpstreamProtocolJDCloudModelArkV3, metadata, false)
			require.True(t, ok)
			assert.Equal(t, "customer-model", api.Creation.Model)
			parameters := map[string]dto.PublicAPIParameter{}
			for _, parameter := range api.Creation.Parameters {
				parameters[parameter.Name] = parameter
			}
			assert.Equal(t, dto.PublicAPIParameter{Name: "bitrate_mode", Type: "any"}, parameters["bitrate_mode"])
			if tc.taskTypes == nil {
				assert.NotContains(t, parameters, "omni_reference_task_type")
			} else {
				assert.Equal(t, tc.taskTypes, parameters["omni_reference_task_type"].Enum)
			}
			raw, err := common.Marshal(api)
			require.NoError(t, err)
			assert.NotContains(t, string(raw), tc.providerModel)
			assert.NotContains(t, string(raw), video.Protocol)
			for _, operation := range api.Operations {
				if operation.Operation == "delete_video" {
					assert.True(t, operation.Supported)
				}
			}
		})
	}
}

func TestViduPublishedContractMatchesBothRegions(t *testing.T) {
	_, info, err := jsplugin.CompileSeedanceExtension(plugins.SeedanceSource(), jsplugin.Options{}, jsplugin.SeedanceHostContract())
	require.NoError(t, err)
	count := 0
	for _, video := range info.Configuration.Videos {
		if video.Protocol != string(dto.VideoUpstreamProtocolViduModelArkV3) {
			continue
		}
		for name, metadata := range video.ModelMetadata {
			count++
			api, ok := VideoAPIFromPlugin("seedance-2-0-vidu-cn", dto.VideoUpstreamProtocolViduModelArkV3, metadata, true)
			require.True(t, ok)
			assert.Equal(t, "/docs/api-reference/videos/seedance-v", api.DocumentationPath)
			parameters := map[string]dto.PublicAPIParameter{}
			for _, parameter := range api.Creation.Parameters {
				parameters[parameter.Name] = parameter
			}
			var fields []string
			for name := range parameters {
				fields = append(fields, name)
			}
			expectedFields := []string{"model", "content", "draft", "resolution", "ratio", "duration", "generate_audio", "watermark", "callback_url", "return_last_frame", "execution_expires_after", "tools", "tools[].type", "safety_identifier"}
			if strings.HasPrefix(name, "viduq3.1-") {
				expectedFields = append(expectedFields, "omni_reference_task_type")
				assert.Equal(t, []string{"auto", "reference", "edit", "extend"}, parameters["omni_reference_task_type"].Enum)
			}
			assert.ElementsMatch(t, expectedFields, fields, name)
			assert.Equal(t, "boolean", parameters["draft"].Type)
			assert.Equal(t, false, parameters["draft"].DefaultValue)
			assert.Equal(t, "object", parameters["content"].ItemType)
			assert.Equal(t, "object", parameters["tools"].ItemType)
			assert.Equal(t, []string{"web_search"}, parameters["tools[].type"].Enum)
			assert.Equal(t, 5, parameters["duration"].DefaultValue)
			assert.Equal(t, []int{-1}, parameters["duration"].SpecialValues)
			assert.Equal(t, "720p", parameters["resolution"].DefaultValue)
			assert.Equal(t, "adaptive", parameters["ratio"].DefaultValue)
			assert.Equal(t, false, parameters["generate_audio"].DefaultValue)
			assert.Equal(t, 172800, parameters["execution_expires_after"].DefaultValue)
			require.NotNil(t, parameters["safety_identifier"].MaxLength)
			assert.Equal(t, 64, *parameters["safety_identifier"].MaxLength)
			assert.Equal(t, "seedance-2-0-vidu-cn", api.Creation.Model)
			raw, err := common.Marshal(api)
			require.NoError(t, err)
			assert.NotContains(t, string(raw), name)
			assert.NotContains(t, string(raw), string(dto.VideoUpstreamProtocolViduModelArkV3))
			for _, operation := range api.Operations {
				if operation.Operation == "delete_video" {
					assert.False(t, operation.Supported)
				}
			}
			if strings.HasPrefix(name, "viduq3.1-") {
				assert.Equal(t, intPointer(30), parameters["duration"].Maximum)
				assert.Equal(t, []string{"480p", "720p", "1080p"}, parameters["resolution"].Enum)
				assert.Equal(t, 30, api.Creation.ContentTypes[1].MaxItems)
				assert.Equal(t, 10, api.Creation.ContentTypes[2].MaxItems)
				assert.Equal(t, 10, api.Creation.ContentTypes[3].MaxItems)
			} else {
				assert.Equal(t, intPointer(15), parameters["duration"].Maximum)
				assert.Equal(t, 9, api.Creation.ContentTypes[1].MaxItems)
				assert.Equal(t, 3, api.Creation.ContentTypes[2].MaxItems)
				assert.Equal(t, 3, api.Creation.ContentTypes[3].MaxItems)
				resolutions := []string{"480p", "720p"}
				if strings.HasSuffix(name, "-std") {
					resolutions = append(resolutions, "1080p", "4k")
				}
				assert.Equal(t, resolutions, parameters["resolution"].Enum)
			}
		}
	}
	assert.Equal(t, 8, count)
}
