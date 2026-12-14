package assets

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/plugins"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestJDAssetActivePlaceholder(t *testing.T) {
	plugin, info, err := jsplugin.CompileSeedanceExtension(plugins.SeedanceSource(), jsplugin.Options{}, jsplugin.SeedanceHostContract())
	require.NoError(t, err)
	const protocol = dto.AssetUpstreamProtocolJDCloud
	const placeholder = `{"Code":"","Message":""}`
	for _, tc := range []struct {
		name, provider, id, detail string
		valid                      bool
	}{
		{"RY ready", "ry", "a", placeholder, true},
		{"RY changed identity", "ry", "b", placeholder, true},
		{"VY changed identity", "vy", "b", placeholder, true},
		{"RY error code", "ry", "a", `{"Code":"Rejected","Message":""}`, false},
		{"RY error text", "ry", "a", `{"Code":"","Message":"rejected"}`, false},
		{"RY extra field", "ry", "a", `{"Code":"","Message":"","CodeN":1}`, false},
		{"RY malformed", "ry", "a", `{"Code":null,"Message":""}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, err := NewPluginAssetAdapter(plugin, info.Configuration.Asset(string(protocol)), protocol, "https://api.example", "fixture", AssetLocation{Provider: tc.provider}, assetHTTPDoerFunc(func(req *http.Request) (*http.Response, error) {
				assert.Equal(t, "/v1/asset/GetAsset", req.URL.Path)
				return assetJSONResponse(`{"Result":{"Id":"` + tc.id + `","Status":"Active","Error":` + tc.detail + `}}`), nil
			}))
			require.NoError(t, err)
			r, err := a.GetAsset(t.Context(), "a")
			if !tc.valid {
				require.Error(t, err)
				assert.Empty(t, r.ReferenceValue)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.id, r.ResourceID)
			assert.Equal(t, tc.id, r.ReferenceValue)
			assert.Equal(t, "active", r.Status)
			if tc.id == "a" {
				prepared, err := a.GetVideoImage(t.Context(), "a")
				require.NoError(t, err)
				assert.Equal(t, "a", prepared.ReferenceValue)
			}
		})
	}
}
