package seedance

import (
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/common"
	taskdto "github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSeedanceJDReferencePairConversion(t *testing.T) {
	for _, library := range []taskdto.AssetUpstreamProtocol{taskdto.AssetUpstreamProtocolNone, taskdto.AssetUpstreamProtocolJDCloud} {
		for _, count := range []int{1, 2, 6, 9} {
			c := seedancePluginTestContext(t)
			pinSeedanceExtensionForTest(t, c)
			req := &taskdto.ModelArkVideoCreateRequest{Model: "alias"}
			for i := 0; i < count; i++ {
				req.Content = append(req.Content, taskdto.ModelArkVideoContent{Type: "image_url", Role: common.GetPointer("reference_image"), ImageURL: &taskdto.VideoMediaURL{URL: fmt.Sprintf("https://1.1.1.1/image-%d.png", i)}})
			}
			relaycommon.SetVideoContractRequest(c, taskdto.VideoContractRequest{ContractID: taskdto.VideoContractModelArkV3, ModelArk: req})
			a := TaskAdaptor{baseURL: "https://example.com", protocol: dto.VideoUpstreamProtocolJDCloudModelArkV3, profile: dto.VideoUpstreamProtocolJDCloudModelArkV3.TransportProfile()}
			conversion, err := a.ensureSeedanceCreateConversion(c, &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{IsModelMapped: true, UpstreamModelName: "sdan-2.5-tdapi", ChannelOtherSettings: taskdto.ChannelOtherSettings{AssetProvider: "tdapi", AssetUpstreamProtocol: library}}})
			require.NoError(t, err)
			if count == 2 {
				assert.Empty(t, conversion.images)
				for _, image := range req.Content {
					assert.Contains(t, string(conversion.body), image.ImageURL.URL)
				}
			} else {
				assert.Len(t, conversion.images, count)
			}
		}
	}
}

func TestSeedanceCompatibleObservation(t *testing.T) {
	for _, sample := range []string{
		`{"status":"succeeded"}`,
		`{"status":"running","error":{}}`,
		`{"status":"succeeded","content":{"video_url":"http://example.com/video"}}`,
		`{"status":"failed","content":{"video_url":"https://example.com/video"}}`,
		`{"status":"failed","task_id":"conflict"}`,
	} {
		_, err := compatibleObservation([]byte(sample), "customer")
		assert.Error(t, err)
	}
	for _, tokens := range []string{"7", "7.0", "1e1", "2147483648", "-1"} {
		body, err := normalizeOfficialTaskUsage([]byte(`{"id":"1","status":"succeeded","model":"private","extra":"private","content":{"video_url":"https://example.com/video","provider":"private"},"usage":{"completion_tokens":`+tokens+`},"usage_source":"private"}`), "1")
		require.NoError(t, err)
		out, err := compatibleObservation(body, "customer")
		require.NoError(t, err)
		assert.NotContains(t, string(out), "private")
		assert.Contains(t, string(out), `"model":"customer"`)
		var payload map[string]any
		require.NoError(t, common.Unmarshal(out, &payload))
		assert.Equal(t, tokens == "7", payload["usage"] != nil)
	}
}
