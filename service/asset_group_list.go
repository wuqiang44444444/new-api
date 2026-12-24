package service

import (
	"context"
	"slices"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/seedanceplugin"
)

func requireAssetGroupOwner(userID int, scope, id, kind string) error {
	owned, err := model.OwnsUpstreamAssetGroup(userID, scope, id, kind)
	if err != nil {
		return ErrAssetLibraryUnavailable
	}
	if !owned {
		return ErrAssetNotFound
	}
	return nil
}

func (library AssetLibrary) ListAssetGroups(ctx context.Context, group string, userID int, modelName string, f model.AssetGroupListFilter) ([]model.AssetGroupSummary, int64, error) {
	if userID <= 0 || f.Page < 1 || f.PageSize < 1 || f.PageSize > 100 || f.Page > 2147483647/f.PageSize ||
		utf8.RuneCountInString(f.Name) > dto.PublicAssetNameMaxCharacters ||
		(f.GroupKind != "" && !model.ValidateAssetKind(f.GroupKind)) || (library == HostedAssets && f.GroupKind == model.AssetKindRealPerson) {
		return nil, 0, ErrInvalidAssetRequest
	}
	ch, _, scope, err := library.resolveAssetAccess(ctx, group, modelName, userID, false)
	if err != nil {
		return nil, 0, err
	}
	var rows []model.AssetGroupSummary
	var total int64
	if library == HostedAssets {
		rows, total, err = model.ListHostedAssetGroups(userID, f)
	} else {
		s := ch.GetOtherSettings()
		entry, e := seedanceplugin.Default.ActiveEntryFor(s.VideoUpstreamProtocol)
		if e != nil || entry.Info.Configuration == nil {
			return nil, 0, ErrAssetLibraryUnavailable
		}
		decl := entry.Info.Configuration.Asset(string(s.AssetUpstreamProtocol))
		if decl == nil {
			return nil, 0, ErrUnsupportedAssetOperation
		}
		effective, e := decl.EffectiveAsset(s.AssetProvider, s.AssetVerificationMode)
		if e != nil {
			return nil, 0, ErrAssetLibraryUnavailable
		}
		if !slices.Contains(effective.Operations, "create_asset_group") && !slices.Contains(effective.Operations, "get_asset_group_verification") {
			return nil, 0, ErrUnsupportedAssetOperation
		}
		rows, total, err = model.ListUpstreamAssetGroups(userID, scope, f)
	}
	if err != nil {
		return nil, 0, ErrAssetLibraryUnavailable
	}
	return rows, total, nil
}
