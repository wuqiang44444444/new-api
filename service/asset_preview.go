package service

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	kitdto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/system_setting"
)

// A preview grant authorizes one resource, not its source URL or an API session.
// It never carries credentials, an object key or a provider download address.
type assetPreviewGrant struct {
	UserID                                   int
	Library                                  AssetLibrary
	Group, Model, Scope, ID, ResultID, Media string
	Expires                                  int64
}

const assetPreviewPurpose = "asset-preview-v1"

func assetPreviewLink(grant assetPreviewGrant) string {
	base, err := url.Parse(strings.TrimSpace(system_setting.ServerAddress))
	if err != nil || base.Hostname() == "" || base.User != nil || (base.Scheme != "https" && !(base.Scheme == "http" && (base.Hostname() == "localhost" || base.Hostname() == "127.0.0.1" || base.Hostname() == "::1"))) {
		return ""
	}
	grant.Expires = time.Now().Add(12 * time.Hour).Unix()
	data, err := common.Marshal(grant)
	if err != nil {
		return ""
	}
	ticket, err := common.EncryptShortLivedSecretForScope(assetPreviewPurpose, string(data))
	if err != nil || len(ticket) > 8192 {
		return ""
	}
	base = base.JoinPath("v1/asset-preview")
	base.RawQuery = url.Values{"access_token": {ticket}}.Encode()
	base.Fragment = ""
	return base.String()
}

var jdAssetBucketHost = regexp.MustCompile(`^ark-[a-z0-9-]+\.tos-[a-z0-9-]+\.volces\.com$`)

func validJDPreviewURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" || (u.Port() != "" && u.Port() != "443") || !jdAssetBucketHost.MatchString(strings.ToLower(u.Hostname())) {
		return false
	}
	q := u.Query()
	return q.Get("X-Tos-Signature") != "" && q.Get("X-Tos-Date") != "" && q.Get("X-Tos-Expires") != ""
}

func ReadAssetPreviewGrant(ticket string) (assetPreviewGrant, error) {
	var grant assetPreviewGrant
	if len(ticket) > 8192 || !strings.HasPrefix(ticket, "v2.") {
		return grant, ErrAssetNotFound
	}
	data, err := common.DecryptShortLivedSecretForScope(assetPreviewPurpose, ticket)
	if err != nil || common.UnmarshalJsonStr(data, &grant) != nil || grant.Expires <= time.Now().Unix() || grant.UserID <= 0 || grant.ID == "" || grant.Model == "" || !model.ValidateAssetMediaType(grant.Media) || (grant.Library != HostedAssets && grant.Library != UpstreamAssets) {
		return grant, ErrAssetNotFound
	}
	return grant, nil
}

// Resolve against the original owner and scope on each read. Never follow a
// changed video reference, a tenant replacement, a deletion or a redirect.
func (g assetPreviewGrant) source(ctx context.Context) (string, string, error) {
	ch, adapter, scope, err := g.Library.resolveAssetAccess(ctx, g.Group, g.Model, g.UserID, g.Library == UpstreamAssets)
	if err != nil || scope != g.Scope {
		return "", "", ErrAssetNotFound
	}
	if g.Library == HostedAssets {
		item, err := model.GetFunCloudHostedAsset(g.UserID, g.ID)
		if err != nil || item == nil || item.MediaType != g.Media {
			return "", "", ErrAssetNotFound
		}
		storeCtx, err := WithImageObjectStore(ctx)
		if err != nil {
			return "", "", ErrAssetLibraryUnavailable
		}
		raw, err := SignFunCloudHostedAssetURL(storeCtx, model.TaskHostedMediaFact{StorageLocation: item.StorageLocation, ObjectKey: item.ObjectKey})
		if err != nil || raw == "" {
			return "", "", ErrAssetLibraryUnavailable
		}
		return raw, item.MimeType, nil
	}
	if ch.GetOtherSettings().AssetUpstreamProtocol != dto.AssetUpstreamProtocolJDCloud || scope == "" {
		return "", "", ErrAssetNotFound
	}
	item, err := model.OwnedAssetSummary(g.UserID, scope, g.ID)
	if err != nil || item == nil || item.MediaType != g.Media || item.Status != "ready" {
		return "", "", ErrAssetNotFound
	}
	result, err := adapter.GetAsset(ctx, g.ID)
	if err != nil || result.ResourceID != g.ResultID || normalizeAssetStatus(result.Status) != "ready" || !validJDPreviewURL(result.PreviewURL) {
		return "", "", ErrAssetUpstreamError
	}
	return result.PreviewURL, "", nil
}

func noPreviewRedirect(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }

var previewClient = &http.Client{Timeout: 2 * time.Minute, CheckRedirect: noPreviewRedirect}
var jdPreviewClient = newJDPreviewClient()

func newJDPreviewClient() *http.Client {
	client := newProtectedFetchHTTPClientWithProxy(nil, nil, func() (*common.SSRFProtection, bool, error) {
		p, err := common.NewSSRFProtectionFromFetchSetting(false, false, false, nil, nil, []string{"443"}, true)
		return p, true, err
	}, func(*http.Request) (*url.URL, error) { return nil, nil })
	client.Timeout = 2 * time.Minute
	client.CheckRedirect = noPreviewRedirect
	return client
}

func (grant assetPreviewGrant) Open(ctx context.Context, byteRange string) (*http.Response, string, error) {
	owner, err := model.GetUserById(grant.UserID, false)
	if err != nil || owner == nil || owner.Status != common.UserStatusEnabled {
		return nil, "", ErrAssetNotFound
	}
	raw, contentType, err := grant.source(ctx)
	if err != nil {
		return nil, "", err
	}
	client := previewClient
	if grant.Library == UpstreamAssets {
		client = jdPreviewClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, "", ErrAssetUpstreamError
	}
	if byteRange != "" {
		req.Header.Set("Range", byteRange)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", ErrAssetUpstreamError
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		resp.Body.Close()
		if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable {
			return nil, "", ErrPreviewRange
		}
		return nil, "", ErrAssetUpstreamError
	}
	if contentType == "" {
		contentType = resp.Header.Get("Content-Type")
	}
	media, _, _ := mime.ParseMediaType(contentType)
	for _, m := range kitdto.PlatformHostedAssetMedia() {
		if m.MediaType == grant.Media && slices.Contains(m.ContentTypes, media) {
			return resp, media, nil
		}
	}
	resp.Body.Close()
	return nil, "", ErrAssetUpstreamError
}

var ErrPreviewRange = errors.New("invalid preview range")
