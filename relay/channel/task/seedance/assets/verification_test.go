package assets

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/plugins"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVerificationRequestsAndExpiry(t *testing.T) {
	plugin, info, err := jsplugin.CompileSeedanceExtension(plugins.SeedanceSource(), jsplugin.Options{}, jsplugin.SeedanceHostContract())
	require.NoError(t, err)
	const jd = dto.AssetUpstreamProtocolJDCloud
	const callback = "https://app.example/return"
	for _, tc := range []struct {
		protocol dto.AssetUpstreamProtocol
		mode     dto.AssetVerificationMode
		required bool
	}{
		{jd, dto.AssetVerificationH5Redirect, true}, {jd, dto.AssetVerificationH5NoRedirect, false},
		{dto.AssetUpstreamProtocolVolcengineAction, "", true}, {dto.AssetUpstreamProtocolBytePlusAction, "", true},
	} {
		t.Run(string(tc.protocol)+string(tc.mode), func(t *testing.T) {
			t.Parallel()
			calls := 0
			project := ""
			if tc.protocol != jd {
				project = "project"
			}
			adapter, err := NewPluginAssetAdapter(plugin, info.Configuration.Asset(string(tc.protocol)), tc.protocol, "https://api.example", "test|fixture", AssetLocation{Project: project, Region: "ap-southeast-1", Provider: "new+one&v=2", VerificationMode: tc.mode}, assetHTTPDoerFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				var body map[string]string
				require.NoError(t, common.DecodeJson(req.Body, &body))
				if tc.protocol == jd {
					assert.Equal(t, "/v1/asset/CreateVisualValidateSession?provider=new%2Bone%26v%3D2", req.URL.RequestURI())
					assert.NotContains(t, body, "ProjectName")
				}
				if tc.required {
					assert.Equal(t, callback, body["CallbackURL"])
				} else {
					assert.Empty(t, body)
				}
				return assetJSONResponse(`{"Result":{"BytedToken":"s","H5Link":"https://verify.example/"}}`), nil
			}))
			require.NoError(t, err)
			_, err = adapter.CreateVerificationSession(t.Context(), VerificationRequest{})
			if tc.required {
				require.ErrorIs(t, err, ErrVerificationRedirectRequired)
				assert.Zero(t, calls)
			} else {
				require.NoError(t, err)
			}
			result, err := adapter.CreateVerificationSession(t.Context(), VerificationRequest{RedirectURL: callback})
			require.NoError(t, err)
			assert.Equal(t, "s", result.SessionID)
			assert.Zero(t, result.ExpiresAt)
			assert.True(t, adapter.Supports("real_person", "image"))
		})
	}
	for _, tc := range []struct {
		extra string
		ok    bool
	}{
		{`,"ExpiresIn":120`, true}, {`,"ExpiresAt":4102444800`, true}, {`,"ExpiresAt":1`, false}, {`,"ExpiresIn":0`, false}, {`,"ExpiresIn":-1`, false}, {`,"ExpiresIn":1.5`, false}, {`,"ExpiresIn":9999999999999999`, false}, {`,"ExpiresAt":null`, false}, {`,"ExpiresIn":"120"`, false}, {`,"Error":{"Code":"denied"}`, false},
	} {
		a, err := NewPluginAssetAdapter(plugin, info.Configuration.Asset(string(jd)), jd, "https://api.example", "test", AssetLocation{Provider: "new", VerificationMode: dto.AssetVerificationH5NoRedirect}, assetHTTPDoerFunc(func(*http.Request) (*http.Response, error) {
			return assetJSONResponse(`{"Result":{"BytedToken":"s","H5Link":"https://verify.example/"` + tc.extra + `}}`), nil
		}))
		require.NoError(t, err)
		start := time.Now().Unix()
		result, err := a.CreateVerificationSession(context.Background(), VerificationRequest{})
		if !tc.ok {
			require.Error(t, err, tc.extra)
			assert.Empty(t, result.H5URL)
			continue
		}
		require.NoError(t, err)
		if tc.extra == `,"ExpiresAt":4102444800` {
			assert.EqualValues(t, 4102444800, result.ExpiresAt)
		} else {
			assert.GreaterOrEqual(t, result.ExpiresAt, start+120)
			assert.LessOrEqual(t, result.ExpiresAt, time.Now().Unix()+120)
		}
	}
}

func TestCMCCVerificationRejectsContradictorySuccess(t *testing.T) {
	adapter, err := publishedCMCCFixture(t, "test|fixture", assetHTTPDoerFunc(func(req *http.Request) (*http.Response, error) {
		if req.Body == nil {
			return assetJSONResponse(`{"state":"OK","errorCode":"AUTH_DENIED","body":{"bytedToken":"s","h5Link":"https://verify.example/"}}`), nil
		}
		return assetJSONResponse(`{"state":"OK","errorCode":"AUTH_DENIED","body":"group"}`), nil
	}))
	require.NoError(t, err)
	entry, err := adapter.CreateVerificationSession(t.Context(), VerificationRequest{})
	require.Error(t, err)
	assert.Empty(t, entry.H5URL)
	result, err := adapter.GetVerificationResult(t.Context(), "s")
	require.Error(t, err)
	assert.Empty(t, result.GroupID)
}

func TestVerificationErrorScope(t *testing.T) {
	plugin, info, err := jsplugin.CompileSeedanceExtension(plugins.SeedanceSource(), jsplugin.Options{}, jsplugin.SeedanceHostContract())
	require.NoError(t, err)
	const jd = dto.AssetUpstreamProtocolJDCloud
	const early = `{"error":{"code":400,"status":"FAILED_RESPONSE","message":"NotFound.example: The specified Example Visual Face token is not found."},"result":null}`
	const empty = `{"ResponseMetadata":{"Action":"GetVisualValidateResult"},"Result":{"GroupId":""}}`
	const unavailable = `{"ResponseMetadata":{"Error":{"Code":"C400999"}}}`
	for _, tc := range []struct {
		provider, body string
		status         int
		retry          []string
		expected       string
		unavailable    bool
	}{
		{"RY", early, 400, nil, "", true},
		{"ry", early, 403, nil, "", false},
		{"ry", strings.Replace(early, "Visual Face", "Access", 1), 400, nil, "", false},
		{"ry", strings.Replace(early, "null", `{"GroupId":"g"}`, 1), 400, nil, "", false},
		{"other", early, 400, nil, "", false},
		{"ry", empty, 200, nil, "", true},
		{"other", empty, 200, nil, "", false},
		{"ry", strings.Replace(empty, `"GroupId":""`, `"GroupId":" "`, 1), 200, nil, "", false},
		{"ry", strings.Replace(empty, `"Action"`, `"Error":{"Code":"Denied"},"Action"`, 1), 200, nil, "", false},
		{"ry", `{"Result":{"GroupId":""}}`, 200, nil, "", false},
		{"nexus", unavailable, 400, nil, "", true},
		{"other", unavailable, 400, nil, "", false},
		{"nexus", unavailable, 403, nil, "", false},
		{"nexus", `{"ResponseMetadata":{"Error":{"Code":"Other"}}}`, 400, nil, "", false},
		{"nexus", "private", 429, []string{"15"}, "15", false},
		{"nexus", "private", 429, []string{"0"}, "0", false},
		{"nexus", "private", 429, []string{"1", "2"}, "", false},
		{"nexus", "private", 429, []string{"-1"}, "", false},
		{"nexus", "private", 429, []string{"1 secret"}, "", false},
		{"nexus", "private", 429, []string{"18446744073709551616"}, "", false},
	} {
		calls := 0
		adapter, err := NewPluginAssetAdapter(plugin, info.Configuration.Asset(string(jd)), jd, "https://api.example", "test", AssetLocation{Provider: tc.provider, VerificationMode: dto.AssetVerificationH5Redirect}, assetHTTPDoerFunc(func(req *http.Request) (*http.Response, error) {
			calls++
			res := assetJSONResponse(tc.body)
			res.StatusCode = tc.status
			res.Header = http.Header{"Retry-After": tc.retry}
			return res, nil
		}))
		require.NoError(t, err)
		_, err = adapter.GetVerificationResult(t.Context(), "s")
		require.Error(t, err, tc.provider, tc.body)
		if tc.unavailable {
			require.ErrorIs(t, err, ErrVerificationSessionUnavailable)
		} else {
			require.NotErrorIs(t, err, ErrVerificationSessionUnavailable)
		}
		if tc.status == http.StatusOK {
			assert.Equal(t, 1, calls)
			continue
		}
		_, createErr := adapter.CreateVerificationSession(t.Context(), VerificationRequest{RedirectURL: "https://client.example/callback"})
		require.Error(t, createErr)
		require.NotErrorIs(t, createErr, ErrVerificationSessionUnavailable)
		var limit *VerificationRateLimitError
		if tc.status == 429 {
			for _, e := range []error{err, createErr} {
				require.ErrorAs(t, e, &limit)
				assert.Equal(t, tc.expected, limit.RetryAfter)
			}
			_, err = adapter.GetAsset(t.Context(), "a")
			require.NotErrorAs(t, err, &limit)
			assert.Equal(t, 3, calls)
		} else {
			assert.Equal(t, 2, calls)
		}
	}
}

func TestJDAssetReviewRequiresConsistentResult(t *testing.T) {
	plugin, info, err := jsplugin.CompileSeedanceExtension(plugins.SeedanceSource(), jsplugin.Options{}, jsplugin.SeedanceHostContract())
	require.NoError(t, err)
	const jd = dto.AssetUpstreamProtocolJDCloud
	for _, tc := range []struct{ body, status, code string }{
		{`{"Id":"b","Status":"Active"}`, "active", ""},
		{`{"Id":"a","Status":"Active","Error":{"Code":"rejected"}}`, "", ""},
		{`{"Id":"a","Status":"Unknown"}`, "", ""},
		{`{"Id":"a"}`, "", ""},
		{`{"Id":"a","Status":"Failed","Error":{"Code":"rejected"}}`, "failed", "rejected"},
		{`{"Id":"a","Status":"Failed"}`, "failed", ""},
		{`{"Id":"a","Status":"Processing"}`, "processing", ""},
	} {
		a, err := NewPluginAssetAdapter(plugin, info.Configuration.Asset(string(jd)), jd, "https://api.example", "test", AssetLocation{Provider: "future"}, assetHTTPDoerFunc(func(*http.Request) (*http.Response, error) {
			return assetJSONResponse(`{"Result":` + tc.body + `}`), nil
		}))
		require.NoError(t, err)
		result, err := a.GetAsset(t.Context(), "a")
		if tc.status == "" {
			require.Error(t, err, tc.body)
		} else {
			require.NoError(t, err)
		}
		assert.Equal(t, tc.status, result.Status)
		assert.Equal(t, tc.code, result.ErrorCode)
		if tc.status == "active" {
			assert.Equal(t, "b", result.ReferenceValue)
		} else {
			assert.Empty(t, result.ReferenceValue)
		}
	}
}
