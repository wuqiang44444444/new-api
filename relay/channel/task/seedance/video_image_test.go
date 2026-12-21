package seedance

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/plugins"
	"github.com/QuantumNous/new-api/relay/channel/task/seedance/assets"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type imageDoer func(*http.Request) (*http.Response, error)

func (do imageDoer) Do(req *http.Request) (*http.Response, error) { return do(req) }

func TestVideoImagePollingAndDeadline(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		budget                   time.Duration
		inputs, creates, queries int
		readyAfter               time.Duration
	}{
		{"processing", 10 * time.Second, 1, 1, 3, 0},
		{"earlier deadline", 750 * time.Millisecond, 1, 1, 2, 0},
		{"queued", 10 * time.Second, 4, 3, 3, 0},
		{"four sources", videoImagePreparationBudget(4), 4, 4, 4, 18 * time.Second},
		{"deadline in second wave", 30 * time.Second, 4, 4, 4, 18 * time.Second},
		{"cancel", 10 * time.Second, 1, 1, 1, 0},
		{"unknown create", 10 * time.Second, 1, 1, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				plugin, info, err := jsplugin.CompileSeedanceExtension(plugins.SeedanceSource(), jsplugin.Options{}, jsplugin.SeedanceHostContract())
				require.NoError(t, err)
				ctx, cancel := context.WithTimeout(t.Context(), tc.budget)
				defer cancel()
				var creates, queries atomic.Int32
				client := imageDoer(func(req *http.Request) (*http.Response, error) {
					var body map[string]string
					if err := common.DecodeJson(req.Body, &body); err != nil {
						return nil, err
					}
					response := `{"Result":{"Id":" id "}}`
					switch req.URL.Path {
					case "/v1/asset/CreateAsset":
						creates.Add(1)
						if tc.name == "unknown create" {
							return nil, io.ErrUnexpectedEOF
						}
					case "/v1/asset/GetAsset":
						assert.Equal(t, " id ", body["Id"])
						n := queries.Add(1)
						if tc.readyAfter > 0 {
							select {
							case <-req.Context().Done():
								return nil, req.Context().Err()
							case <-time.After(tc.readyAfter):
							}
							response = `{"Result":{"Id":" id ","Status":"Active"}}`
							break
						}
						if tc.name == "queued" {
							<-req.Context().Done()
							return nil, req.Context().Err()
						}
						if tc.name == "cancel" {
							cancel()
						}
						if n == 1 {
							return nil, io.ErrUnexpectedEOF
						}
						response = `{"Result":{"Id":" id ","Status":"Processing"}}`
						if n == 3 {
							response = `{"Result":{"Id":" id ","Status":"Active"}}`
						}
					default:
						return nil, errors.New("unexpected request")
					}
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(response))}, nil
				})
				protocol := dto.AssetUpstreamProtocolJDCloud
				adapter, err := assets.NewPluginAssetAdapter(plugin, info.Configuration.Asset(string(protocol)), protocol, "https://example.test", "fixture", assets.AssetLocation{Provider: "test"}, client)
				require.NoError(t, err)
				images := make([]*videoImage, tc.inputs)
				for i := range images {
					images[i] = &videoImage{source: "https://1.1.1.1/image/" + strconv.Itoa(i)}
				}
				err = prepareVideoImageBatch(ctx, images, adapter, "group", 3600)
				switch tc.name {
				case "processing", "four sources":
					require.NoError(t, err)
					for _, image := range images {
						assert.Equal(t, "asset:// id ", image.reference)
					}
				case "cancel":
					require.ErrorIs(t, err, context.Canceled)
				case "unknown create":
					require.ErrorIs(t, err, io.ErrUnexpectedEOF)
				default:
					require.ErrorIs(t, err, context.DeadlineExceeded)
				}
				assert.EqualValues(t, tc.creates, creates.Load())
				assert.EqualValues(t, tc.queries, queries.Load())
			})
		})
	}
}

func TestVideoImagePreparationBudgetCapsWaitingTime(t *testing.T) {
	assert.Equal(t, 30*time.Second, videoImagePreparationBudget(3))
	assert.Equal(t, 55*time.Second, videoImagePreparationBudget(4))
	assert.Equal(t, 80*time.Second, videoImagePreparationBudget(100))
}

func TestVideoImagePluginDeclaration(t *testing.T) {
	for name, change := range map[string]string{
		"empty":          `video.videoImageAssetProtocol = ""`,
		"null":           `video.videoImageAssetProtocol = null`,
		"unknown":        `video.videoImageAssetProtocol = "missing"`,
		"hosted":         `video.videoImageAssetProtocol = "none"`,
		"unpaired":       `video.assetProtocols = ["none"]`,
		"wrong protocol": `const v=meta.channelConfiguration.videos.find(v=>v.protocol==="vidu_modelark_v3"); v.assetProtocols.push(asset.protocol); v.videoImageAssetProtocol=asset.protocol`,
		"missing create": `asset.operations=asset.operations.filter(op=>op!=="create_asset")`,
		"missing get":    `asset.operations=asset.operations.filter(op=>op!=="get_asset")`,
		"missing image":  `asset.media=asset.media.filter(m=>m.mediaType!=="image")`,
		"orphan pair":    `delete video.videoImageAssetProtocol`,
		"omitted":        `delete video.videoImageAssetProtocol;delete video.directJDReferencePair`,
	} {
		t.Run(name, func(t *testing.T) {
			source := plugins.SeedanceSource() + `
const video=meta.channelConfiguration.videos.find(v=>v.protocol==="jdcloud_modelark_v3");
const asset=meta.channelConfiguration.assets.find(a=>a.protocol==="jdcloud_assets_v1");
` + change
			_, info, err := jsplugin.CompileSeedanceExtension(source, jsplugin.Options{}, jsplugin.SeedanceHostContract())
			if name == "omitted" {
				require.NoError(t, err)
				assert.Empty(t, info.Configuration.VideoImageAssetProtocol("jdcloud_modelark_v3"))
				return
			}
			require.Error(t, err)
		})
	}
}

func TestVideoImageRejectsAlteredPluginRequestBeforeSending(t *testing.T) {
	for name, change := range map[string]string{
		"provider":    "request.path += '&provider=other'",
		"action":      "request.path = request.path.replace('CreateAsset', 'GetAsset')",
		"method":      "request.method = 'GET'",
		"project":     "request.body.ProjectName = 'other'",
		"group":       "request.body.GroupId = 'other'",
		"url":         "request.body.URL = 'https://example.test/other'",
		"extra field": "request.body.extra = request.body.URL",
		"lookup":      "request.body.Id = 'other'",
	} {
		t.Run(name, func(t *testing.T) {
			source := plugins.SeedanceSource() + `
const hooks = seedanceAssets.jdcloud_assets_v1;
const originalBuild = hooks.buildRequest;
hooks.buildRequest = (input) => {
  const request = originalBuild(input);
  ` + change + `;
  return request;
};
`
			plugin, info, err := jsplugin.CompileSeedanceExtension(source, jsplugin.Options{}, jsplugin.SeedanceHostContract())
			require.NoError(t, err)
			client := imageDoer(func(*http.Request) (*http.Response, error) {
				t.Error("unexpected outgoing asset request")
				return nil, errors.New("unexpected request")
			})
			protocol := dto.AssetUpstreamProtocolJDCloud
			adapter, err := assets.NewPluginAssetAdapter(plugin, info.Configuration.Asset(string(protocol)), protocol, "https://example.test", "fixture", assets.AssetLocation{Provider: "test", Project: "studio"}, client)
			require.NoError(t, err)
			if name == "lookup" {
				_, err = adapter.GetVideoImage(t.Context(), "original")
			} else {
				_, err = adapter.CreateVideoImage(t.Context(), "group", "https://example.test/source", time.Time{}, 3600)
			}
			require.ErrorContains(t, err, "invalid video image operation")
		})
	}
}

func TestJDVideoImageReferenceIsPrivateInErrors(t *testing.T) {
	message := JDCloudVideoErrorMessage("Could not use ASSET:// hidden opaque value during generation")
	assert.NotContains(t, message, "hidden")
	assert.NotContains(t, message, "opaque")
	assert.NotEmpty(t, message)
	code, message := safeJDVideoError("InvalidGeometry", "Incorrect geometry for img123 using asset:// img123 ", []string{"ry", " img123 "})
	assert.Equal(t, "InvalidGeometry", code)
	assert.Equal(t, "Incorrect geometry for [redacted] using [redacted]", message)
	code, message = safeJDVideoError("asset-hidden", "AssetId: unknown opaque reference", nil)
	assert.Empty(t, code)
	assert.NotContains(t, message, "unknown")
}
