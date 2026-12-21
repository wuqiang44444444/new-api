package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	kitdto "github.com/QuantumNous/new-api/relaykit/dto"
)

type assetCallerKey struct{}
type assetCaller struct {
	app              int
	domain, internal string
}

func WithAssetCaller(ctx context.Context, app int) context.Context {
	return context.WithValue(ctx, assetCallerKey{}, &assetCaller{app: app})
}
func assetCreator(ctx context.Context) *int {
	if caller, ok := ctx.Value(assetCallerKey{}).(*assetCaller); ok && caller.app > 0 {
		return &caller.app
	}
	return nil
}
func isInternalGroup(ctx context.Context, id string) bool {
	caller, ok := ctx.Value(assetCallerKey{}).(*assetCaller)
	return ok && id != "" && caller.internal == id
}
func freezeAssetCaller(ctx context.Context, ch *model.Channel) error {
	caller, ok := ctx.Value(assetCallerKey{}).(*assetCaller)
	if !ok {
		return nil
	}
	var err error
	caller.domain, caller.internal, err = ch.AssetObservationDomain(ctx)
	if errors.Is(err, model.ErrAssetIndexScopeUnavailable) {
		common.SysError("asset creation index scope unavailable")
		return nil
	}
	if err != nil {
		caller.domain = ""
		common.SysError("asset creation index scope unavailable")
		return ErrAssetLibraryUnavailable
	}
	return nil
}

func observeAsset(ctx context.Context, user int, requested string, item model.AssetListItem) {
	caller, _ := ctx.Value(assetCallerKey{}).(*assetCaller)
	if caller == nil || caller.domain == "" || caller.app <= 0 {
		return
	}
	scope := model.AssetListScope{User: user, App: caller.app, Kind: item.Object, Domain: caller.domain}
	if err := scope.Observe(ctx, requested, item, false); err != nil {
		common.SysError("asset creation index write failed")
	}
}
func observedAsset(ctx context.Context, user int, requested string, protocol dto.AssetUpstreamProtocol, response dto.AssetResponse) dto.AssetResponse {
	if isInternalGroup(ctx, response.AssetGroupID) {
		response.AssetGroupID = ""
	}
	if requested == "" || requested == response.ID || protocol == dto.AssetUpstreamProtocolJDCloud || protocol == dto.AssetUpstreamProtocolJDCloudRY {
		observeAsset(ctx, user, requested, model.AssetListItem{Object: "asset", ID: response.ID, Reference: response.Reference, Status: response.Status})
	}
	return response
}

type AssetPage struct {
	Object string                `json:"object"`
	Data   []model.AssetListItem `json:"data"`
	Next   *string               `json:"next_cursor"`
}

func assetCursorSignature(scope model.AssetListScope, payload string) string {
	mac := hmac.New(sha256.New, []byte(common.SessionSecret))
	data, _ := common.Marshal(scope)
	mac.Write(data)
	mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func ListAssetRecords(ctx context.Context, group string, user, app int, name, kind, cursor string, limit int) (AssetPage, error) {
	var page AssetPage
	if app <= 0 || user <= 0 || limit < 1 || limit > 100 || len(cursor) > 512 {
		return page, ErrInvalidAssetRequest
	}
	name = strings.TrimSpace(name)
	ch, adapter, err := assetAdapterForModel(ctx, group, name, user, false)
	if err != nil {
		return page, err
	}
	scope := model.AssetListScope{User: user, App: app, Domain: "platform_hosted_user", Model: name, Kind: kind}
	if adapter.Profile() != kitdto.AssetUpstreamProfileFunCloudHosted {
		if a, ok := adapter.(interface{ SupportsCreation(bool) bool }); !ok || !a.SupportsCreation(kind == "asset_group") {
			return page, ErrUnsupportedAssetOperation
		}
		if caller, ok := ctx.Value(assetCallerKey{}).(*assetCaller); ok {
			if caller.domain == "" {
				return page, ErrAssetLibraryUnavailable
			}
			scope.Domain, scope.InternalGroup = caller.domain, caller.internal
		} else {
			scope.Domain, scope.InternalGroup, err = ch.AssetObservationDomain(ctx)
			if err != nil {
				return page, ErrAssetLibraryUnavailable
			}
		}
	}
	var pos model.AssetPosition
	if cursor != "" {
		raw, sig, ok := strings.Cut(cursor, ".")
		data, decodeErr := base64.RawURLEncoding.DecodeString(raw)
		if !ok || decodeErr != nil || !hmac.Equal([]byte(sig), []byte(assetCursorSignature(scope, raw))) || common.Unmarshal(data, &pos) != nil || pos.Row == "" {
			return page, ErrInvalidAssetRequest
		}
	}
	items, next, err := scope.Page(ctx, pos, limit)
	if err != nil {
		return page, ErrAssetLibraryUnavailable
	}
	page.Object = "list"
	page.Data = items
	if next != nil {
		bytes, err := common.Marshal(next)
		if err != nil {
			return page, ErrAssetLibraryUnavailable
		}
		raw := base64.RawURLEncoding.EncodeToString(bytes)
		token := raw + "." + assetCursorSignature(scope, raw)
		page.Next = &token
	}
	return page, nil
}
