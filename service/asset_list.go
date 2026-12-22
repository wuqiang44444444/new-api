package service

import (
	"context"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
)

func requireAssetOwner(userID int, scope, id string) error {
	owned, err := model.OwnsUpstreamAsset(userID, scope, id)
	if err != nil {
		return ErrAssetLibraryUnavailable
	}
	if !owned {
		return ErrAssetNotFound
	}
	return nil
}

func (library AssetLibrary) ListAssets(ctx context.Context, group string, userID int, modelName string, f model.AssetListFilter) ([]model.AssetSummary, int64, error) {
	if userID <= 0 || f.Page < 1 || f.PageSize < 1 || f.PageSize > 100 || f.Page > 2147483647/f.PageSize ||
		utf8.RuneCountInString(f.Name) > dto.PublicAssetNameMaxCharacters ||
		(f.MediaType != "" && !model.ValidateAssetMediaType(f.MediaType)) ||
		(f.Status != "" && f.Status != "ready" && f.Status != "processing" && f.Status != "failed") {
		return nil, 0, ErrInvalidAssetRequest
	}
	_, _, scope, err := library.resolveAssetAccess(ctx, group, modelName, userID, false)
	if err != nil {
		return nil, 0, err
	}
	var items []model.AssetSummary
	var total int64

	if library == HostedAssets {
		items, total, err = model.ListHostedAssets(userID, f)
	} else {
		items, total, err = model.ListUpstreamAssets(userID, scope, f)
	}
	if err != nil {
		return nil, 0, ErrAssetLibraryUnavailable
	}
	return items, total, nil
}
