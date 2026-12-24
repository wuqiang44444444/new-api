package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/clienterrlog"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/seedanceplugin"
	assetadapter "github.com/QuantumNous/new-api/relay/channel/task/seedance/assets"
	kitdto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/asset_setting"
)

// AssetLibrary is selected by the endpoint. Resource IDs and request fields
// never choose a library or trigger a second lookup.
type AssetLibrary uint8

const (
	HostedAssets AssetLibrary = iota + 1
	UpstreamAssets
)

func (library AssetLibrary) CreateAsset(ctx context.Context, group string, userID int, req dto.CreateAssetRequest) (dto.AssetResponse, error) {
	req.Name = strings.TrimSpace(req.Name)
	req.AssetKind = strings.TrimSpace(req.AssetKind)
	req.MediaType = strings.TrimSpace(req.MediaType)
	req.Model = strings.TrimSpace(req.Model)
	clienterrlog.Attach(ctx, clienterrlog.Report{Model: req.Model, Detail: assetKindMediaDetail(req.AssetKind, req.MediaType)})
	if req.Name == "" || len([]rune(req.Name)) > dto.PublicAssetNameMaxCharacters || req.Model == "" ||
		!model.ValidateAssetKind(req.AssetKind) || !model.ValidateAssetMediaType(req.MediaType) {
		AttachAssetClientError(ctx, ErrInvalidAssetRequest, clienterrlog.Report{})
		return dto.AssetResponse{}, ErrInvalidAssetRequest
	}
	if req.ManagementMode != "" && (library != HostedAssets || req.ManagementMode != "platform_hosted") {
		AttachAssetClientError(ctx, ErrInvalidAssetRequest, clienterrlog.Report{})
		return dto.AssetResponse{}, ErrInvalidAssetRequest
	}
	if strings.TrimSpace(req.Source.Type) != "url" {
		AttachAssetClientError(ctx, ErrAssetURLRequired, clienterrlog.Report{})
		return dto.AssetResponse{}, ErrAssetURLRequired
	}

	config := asset_setting.Current()
	if !config.Enabled {
		return dto.AssetResponse{}, ErrAssetLibraryUnavailable
	}
	remoteURL, err := validateRemoteAssetURL(req.Source.URL, config.RemoteURLMaxLength)
	if err != nil {
		return dto.AssetResponse{}, err
	}
	if library == UpstreamAssets && (strings.Contains(req.Name, remoteURL) || strings.Contains(req.AssetGroupID, remoteURL)) {
		return dto.AssetResponse{}, ErrInvalidAssetRequest
	}
	channel, adapter, scope, err := library.resolveAssetAccess(ctx, group, req.Model, userID, true)
	if err != nil {
		return dto.AssetResponse{}, err
	}
	settings := channel.GetOtherSettings()
	hosted := adapter.Profile() == kitdto.AssetUpstreamProfileFunCloudHosted
	if !hosted {
		if settings.AssetMinURLTTLSeconds <= 0 {
			return dto.AssetResponse{}, ErrAssetUpstreamUnavailable
		}
		if err := validateRemoteAssetTTL(req.Source.ExpiresAt, settings.AssetMinURLTTLSeconds, time.Now()); err != nil {
			AttachAssetClientError(ctx, err, clienterrlog.Report{
				Model:  req.Model,
				Detail: map[string]string{"required_min_ttl_seconds": fmt.Sprintf("%d", settings.AssetMinURLTTLSeconds)},
			})
			return dto.AssetResponse{}, err
		}
	}
	if !adapter.Supports(req.AssetKind, req.MediaType) {
		AttachAssetClientError(ctx, ErrUnsupportedAssetType, clienterrlog.Report{})
		return dto.AssetResponse{}, ErrUnsupportedAssetType
	}
	groupPolicy, err := seedanceAssetGroupPolicy(adapter)
	if err != nil {
		return dto.AssetResponse{}, err
	}
	assetGroupID, err := resolveAssetGroupID(channel, req.AssetKind, req.AssetGroupID, groupPolicy)
	if err != nil {
		AttachAssetClientError(ctx, err, clienterrlog.Report{})
		return dto.AssetResponse{}, err
	}

	if library == UpstreamAssets && assetGroupID != "" && strings.TrimSpace(req.AssetGroupID) == "" {
		// A credential change can replace the tenant between adapter selection and default group lookup.
		if current, err := model.ChannelAssetReuseScope(channel.Id); err != nil || current != scope {
			return dto.AssetResponse{}, ErrAssetLibraryUnavailable
		}
	}
	// Only a caller-selected, effective group needs ownership. The internal
	// default is not a customer resource and group-less protocols ignore this field.
	if library == UpstreamAssets && strings.TrimSpace(req.AssetGroupID) != "" && assetGroupID != "" {
		if err := requireAssetGroupOwner(userID, scope, assetGroupID, req.AssetKind); err != nil {
			return dto.AssetResponse{}, err
		}
	}
	assetRequest := assetadapter.AssetRequest{
		GroupResourceID: assetGroupID,
		URL:             remoteURL,
		Name:            req.Name,
		MediaType:       req.MediaType,
	}
	if settings.AssetUpstreamProtocol == dto.AssetUpstreamProtocolFunCloudMaterial || hosted {
		source, sourceErr := openFunCloudAssetSource(ctx, remoteURL, req.MediaType)
		if sourceErr != nil {
			return dto.AssetResponse{}, sourceErr
		}
		defer source.Body.Close()
		if hosted && source.Status != http.StatusOK {
			clienterrlog.Attach(ctx, clienterrlog.Report{Stage: "source_fetch", Reason: "source_http_error"})
			return dto.AssetResponse{}, ErrInvalidAssetRequest
		}
		assetRequest.Source = source.Body
		assetRequest.SourceType = source.ContentType
		assetRequest.SourceMaxBytes = funCloudMaterialMaxBytes
		assetRequest.SourceFilename = source.Filename
	}
	startedAt := time.Now()
	result, err := adapter.CreateAsset(ctx, assetRequest)
	if err != nil {
		observeAssetChannelAlert(ctx, "asset_create", req.Model, channel, err)
		return dto.AssetResponse{}, normalizeAssetAdapterError(ctx, "create", req.Model, channel, time.Since(startedAt), err)
	}
	if strings.TrimSpace(result.ResourceID) == "" {
		common.SysError("Seedance asset creation returned no resource id")
		return dto.AssetResponse{}, ErrAssetUpstreamError
	}
	observeAssetChannelAlert(ctx, "asset_create", req.Model, channel, nil)
	response := assetResponse(settings.AssetUpstreamProtocol, req.Model, result.ResourceID, result)
	if library == UpstreamAssets {
		if strings.Contains(response.ID, remoteURL) {
			return dto.AssetResponse{}, ErrAssetUpstreamError
		}
		item := model.AssetSummary{
			AssetTimes:        providerTimes(result.CreateTime, result.UpdateTime),
			LastInferenceTime: assetTimeMicros(result.LastInferenceTime), FailedWithError: response.ErrorCode != "",
			ID: response.ID, Name: req.Name, MediaType: req.MediaType, Status: response.Status, GroupID: req.AssetGroupID,
		}
		if strings.TrimSpace(item.GroupID) == "" || assetGroupID == "" {
			item.GroupID = ""
		}
		referenceID := ""
		if response.Status == "ready" {
			referenceID = strings.TrimPrefix(response.Reference, "asset://")
		}
		if err := model.RecordUpstreamAssetReference(userID, scope, item, referenceID); err != nil {
			common.SysError("upstream asset created but ownership could not be recorded")
			return dto.AssetResponse{}, ErrAssetLibraryUnavailable
		}
	}
	return response, nil
}

func (library AssetLibrary) GetAsset(ctx context.Context, group string, userID int, modelName, resourceID string) (dto.AssetResponse, error) {
	clienterrlog.Attach(ctx, clienterrlog.Report{Model: strings.TrimSpace(modelName)})
	modelName, _, err := validateAssetLookup(modelName, resourceID)
	if err != nil {
		return dto.AssetResponse{}, err
	}
	channel, adapter, scope, err := library.resolveAssetAccess(ctx, group, modelName, userID, true)
	if err != nil {
		return dto.AssetResponse{}, err
	}
	protocol := channel.GetOtherSettings().AssetUpstreamProtocol
	resourceID = assetProtocolID(protocol, resourceID)
	var item *model.AssetSummary
	if library == UpstreamAssets {
		item, err = model.OwnedAssetSummary(userID, scope, resourceID)
		if err != nil {
			return dto.AssetResponse{}, ErrAssetLibraryUnavailable
		}
		if item == nil {
			return dto.AssetResponse{}, ErrAssetNotFound
		}
	}
	startedAt := time.Now()
	result, err := adapter.GetAsset(ctx, resourceID)
	if err != nil {
		observeAssetChannelAlert(ctx, "asset_get", modelName, channel, err)
		return dto.AssetResponse{}, normalizeAssetAdapterError(ctx, "get", modelName, channel, time.Since(startedAt), err)
	}
	observeAssetChannelAlert(ctx, "asset_get", modelName, channel, nil)
	response := assetResponse(protocol, modelName, resourceID, result)
	response.ProjectName = "default"
	response.Name, response.MediaType = result.Name, result.MediaType
	times := providerTimes(result.CreateTime, result.UpdateTime)
	last := assetTimeMicros(result.LastInferenceTime)
	if library == UpstreamAssets {
		response.Name, response.MediaType = item.Name, item.MediaType
		if response.AssetGroupID == "" {
			response.AssetGroupID = item.GroupID
		}
		if times.ProviderUpdateTime > 0 && item.ProviderUpdateTime > times.ProviderUpdateTime {
			return dto.AssetResponse{}, ErrAssetUpstreamError
		}
		times = mergeAssetTimes(item.AssetTimes, times)
		last = max(last, item.LastInferenceTime)
		item.AssetTimes, item.LastInferenceTime = times, last
		item.Status, item.FailedWithError = response.Status, response.ErrorCode != ""
		if strings.TrimSpace(result.ResourceID) == "" {
			return dto.AssetResponse{}, ErrAssetUpstreamError
		}
		if response.ID != resourceID {
			if (protocol != dto.AssetUpstreamProtocolJDCloud && protocol != dto.AssetUpstreamProtocolJDCloudRY) || response.Status != "ready" || response.Reference != "asset://"+response.ID {
				return dto.AssetResponse{}, ErrAssetUpstreamError
			}
		}
		if response.AssetGroupID != "" {
			owned, err := model.OwnsUpstreamAssetGroup(userID, scope, response.AssetGroupID, "")
			if err != nil {
				return dto.AssetResponse{}, ErrAssetLibraryUnavailable
			}
			if !owned {
				response.AssetGroupID = ""
			}
		}
		if response.Status == "ready" && response.Reference != "" {
			err = model.ConfirmUpstreamAssetDetails(userID, scope, resourceID, strings.TrimPrefix(response.Reference, "asset://"), *item)
			if errors.Is(err, model.ErrAssetReferenceConflict) {
				return dto.AssetResponse{}, ErrAssetUpstreamError
			}
		} else {
			err = model.RefreshAssetDetails(userID, scope, resourceID, *item)
		}
		if err != nil {
			return dto.AssetResponse{}, ErrAssetLibraryUnavailable
		}
	}
	response.CreateTime, response.UpdateTime = model.AssetTimestamp(times.ProviderCreateTime), model.AssetTimestamp(times.ProviderUpdateTime)
	response.LastInferenceTime = model.AssetTimestamp(last)
	if response.Status == "ready" && (library == HostedAssets || (protocol == dto.AssetUpstreamProtocolJDCloud && validJDPreviewURL(result.PreviewURL))) {
		response.URL = assetPreviewLink(assetPreviewGrant{UserID: userID, Group: group, Model: modelName, Scope: scope, ID: resourceID, ResultID: response.ID, Media: response.MediaType, Library: library})
	}
	return response, nil
}

func (library AssetLibrary) UpdateAsset(ctx context.Context, group string, userID int, resourceID string, req dto.UpdateAssetRequest) (dto.AssetResponse, error) {
	req.Model = strings.TrimSpace(req.Model)
	clienterrlog.Attach(ctx, clienterrlog.Report{Model: req.Model})
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len([]rune(req.Name)) > dto.PublicAssetNameMaxCharacters {
		return dto.AssetResponse{}, ErrInvalidAssetRequest
	}
	modelName, _, err := validateAssetLookup(req.Model, resourceID)
	if err != nil {
		return dto.AssetResponse{}, err
	}
	channel, adapter, scope, err := library.resolveAssetAccess(ctx, group, modelName, userID, true)
	if err != nil {
		return dto.AssetResponse{}, err
	}
	resourceID = assetProtocolID(channel.GetOtherSettings().AssetUpstreamProtocol, resourceID)
	if library == UpstreamAssets {
		if err := requireAssetOwner(userID, scope, resourceID); err != nil {
			return dto.AssetResponse{}, err
		}
	}
	startedAt := time.Now()
	result, err := adapter.UpdateAsset(ctx, resourceID, req.Name)
	if err != nil {
		observeAssetChannelAlert(ctx, "asset_update", modelName, channel, err)
		return dto.AssetResponse{}, normalizeAssetAdapterError(ctx, "update", modelName, channel, time.Since(startedAt), err)
	}
	observeAssetChannelAlert(ctx, "asset_update", modelName, channel, nil)
	response := assetResponse(channel.GetOtherSettings().AssetUpstreamProtocol, modelName, resourceID, result)
	if library == UpstreamAssets {
		if response.ID != resourceID {
			return dto.AssetResponse{}, ErrAssetUpstreamError
		}
		if err := model.RefreshUpstreamAsset(userID, scope, resourceID, req.Name, ""); err != nil {
			return dto.AssetResponse{}, ErrAssetLibraryUnavailable
		}
	}
	return response, nil
}

func (library AssetLibrary) DeleteAsset(ctx context.Context, group string, userID int, modelName, resourceID string) error {
	clienterrlog.Attach(ctx, clienterrlog.Report{Model: strings.TrimSpace(modelName)})
	modelName, _, err := validateAssetLookup(modelName, resourceID)
	if err != nil {
		return err
	}
	channel, adapter, scope, err := library.resolveAssetAccess(ctx, group, modelName, userID, true)
	if err != nil {
		return err
	}
	resourceID = assetProtocolID(channel.GetOtherSettings().AssetUpstreamProtocol, resourceID)
	if library == UpstreamAssets {
		if err := requireAssetOwner(userID, scope, resourceID); err != nil {
			return err
		}
	}
	if remote, ok := adapter.(*assetadapter.PluginAssetAdapter); ok && !remote.SupportsDeletion() {
		return ErrUnsupportedAssetOperation
	}
	startedAt := time.Now()
	err = adapter.DeleteAsset(ctx, resourceID)
	observeAssetChannelAlert(ctx, "asset_delete", modelName, channel, err)
	err = normalizeAssetAdapterError(ctx, "delete", modelName, channel, time.Since(startedAt), err)
	if library == UpstreamAssets && (err == nil || errors.Is(err, ErrAssetNotFound)) {
		if dbErr := model.RefreshUpstreamAsset(userID, scope, resourceID, "", "deleted"); dbErr != nil {
			return ErrAssetLibraryUnavailable
		}
	}
	return err
}

func (library AssetLibrary) CreateAssetGroup(ctx context.Context, group string, userID int, req dto.CreateAssetGroupRequest) (dto.AssetGroupResponse, error) {
	req.Name = strings.TrimSpace(req.Name)
	req.Description = strings.TrimSpace(req.Description)
	req.GroupKind = strings.TrimSpace(req.GroupKind)
	req.Model = strings.TrimSpace(req.Model)
	clienterrlog.Attach(ctx, clienterrlog.Report{Model: req.Model})
	req.RedirectURL = strings.TrimSpace(req.RedirectURL)
	if (req.GroupKind == model.AssetKindGeneral && req.Name == "") || len([]rune(req.Name)) > dto.PublicAssetNameMaxCharacters || len([]rune(req.Description)) > 300 ||
		req.Model == "" || (req.ManagementMode != "" && (library != HostedAssets || req.ManagementMode != "platform_hosted" || req.GroupKind != model.AssetKindGeneral)) || (req.GroupKind != model.AssetKindGeneral && req.GroupKind != model.AssetKindRealPerson) {
		return dto.AssetGroupResponse{}, ErrInvalidAssetRequest
	}
	if req.RedirectURL != "" {
		if _, err := validProviderURL(req.RedirectURL); err != nil {
			return dto.AssetGroupResponse{}, ErrInvalidAssetRequest
		}
	}
	if req.GroupKind == model.AssetKindGeneral && req.Name == DefaultAssetGroupName {
		return dto.AssetGroupResponse{}, ErrReservedAssetGroupName
	}
	channel, adapter, scope, err := library.resolveAssetAccess(ctx, group, req.Model, userID, true)
	if err != nil {
		return dto.AssetGroupResponse{}, err
	}

	if req.GroupKind == model.AssetKindRealPerson {
		verification, ok := adapter.(assetadapter.VerificationAdapter)
		if !ok {
			return dto.AssetGroupResponse{}, ErrUnsupportedAssetOperation
		}
		startedAt := time.Now()
		result, err := verification.CreateVerificationSession(ctx, assetadapter.VerificationRequest{
			RedirectURL: req.RedirectURL,
			ProjectName: channel.GetOtherSettings().AssetProviderProject,
		})
		if err != nil {
			observeAssetChannelAlert(ctx, "asset_verification_create", req.Model, channel, err)
			return dto.AssetGroupResponse{}, normalizeAssetAdapterError(ctx, "verification_create", req.Model, channel, time.Since(startedAt), err)
		}
		result.SessionID = assetProtocolID(channel.GetOtherSettings().AssetUpstreamProtocol, result.SessionID)
		result.H5URL = strings.TrimSpace(result.H5URL)
		if !validVerificationEntry(result, time.Now().Unix()) {
			return dto.AssetGroupResponse{}, ErrAssetUpstreamError
		}
		if _, err := validProviderURL(result.H5URL); err != nil {
			return dto.AssetGroupResponse{}, ErrAssetUpstreamError
		}
		if err := model.RecordAssetVerificationOwner(userID, scope, result.SessionID); err != nil {
			return dto.AssetGroupResponse{}, ErrAssetLibraryUnavailable
		}
		observeAssetChannelAlert(ctx, "asset_verification_create", req.Model, channel, nil)
		return dto.AssetGroupResponse{
			Object:          "asset_group_verification",
			ID:              result.SessionID,
			Model:           req.Model,
			Status:          "processing",
			VerificationURL: result.H5URL,
			ExpiresAt:       result.ExpiresAt,
		}, nil
	}

	groupAdapter, ok := adapter.(assetadapter.GroupAdapter)
	if !ok {
		return dto.AssetGroupResponse{}, ErrUnsupportedAssetOperation
	}
	startedAt := time.Now()
	result, err := groupAdapter.CreateGroup(ctx, assetadapter.GroupRequest{
		Name: req.Name, Description: req.Description, GroupType: "AIGC",
	})
	if err != nil {
		observeAssetChannelAlert(ctx, "asset_group_create", req.Model, channel, err)
		return dto.AssetGroupResponse{}, normalizeAssetAdapterError(ctx, "asset_group", req.Model, channel, time.Since(startedAt), err)
	}
	if strings.TrimSpace(result.ResourceID) == "" {
		return dto.AssetGroupResponse{}, ErrAssetUpstreamError
	}
	observeAssetChannelAlert(ctx, "asset_group_create", req.Model, channel, nil)
	response := assetGroupResponse(channel.GetOtherSettings().AssetUpstreamProtocol, req.Model, result.ResourceID, result)
	if library == UpstreamAssets {
		item := model.AssetGroupSummary{AssetTimes: providerTimes(result.CreateTime, result.UpdateTime), ID: response.ID, Name: req.Name, Description: req.Description}
		if err := channel.RegisterCustomerGroup(userID, scope, item, ""); err != nil {
			return dto.AssetGroupResponse{}, ErrAssetLibraryUnavailable
		}
	}
	return response, nil
}

func (library AssetLibrary) GetAssetGroup(ctx context.Context, group string, userID int, modelName, resourceID string, verificationSession bool) (dto.AssetGroupResponse, error) {
	clienterrlog.Attach(ctx, clienterrlog.Report{Model: strings.TrimSpace(modelName)})
	modelName, _, err := validateAssetLookup(modelName, resourceID)
	if err != nil {
		return dto.AssetGroupResponse{}, err
	}
	channel, adapter, scope, err := library.resolveAssetAccess(ctx, group, modelName, userID, true)
	if err != nil {
		return dto.AssetGroupResponse{}, err
	}
	protocol := channel.GetOtherSettings().AssetUpstreamProtocol
	resourceID = assetProtocolID(protocol, resourceID)
	if plugin, ok := adapter.(*assetadapter.PluginAssetAdapter); ok {
		operation := "get_asset_group"
		if verificationSession {
			operation = "get_asset_group_verification"
		}
		if !plugin.SupportsOperation(operation) {
			return dto.AssetGroupResponse{}, ErrUnsupportedAssetOperation
		}
	}
	if verificationSession {
		verification, ok := adapter.(assetadapter.VerificationAdapter)
		if !ok {
			return dto.AssetGroupResponse{}, ErrUnsupportedAssetOperation
		}
		owned, err := model.OwnsAssetVerification(userID, scope, resourceID)
		if err != nil {
			return dto.AssetGroupResponse{}, ErrAssetLibraryUnavailable
		}
		if !owned {
			return dto.AssetGroupResponse{}, ErrAssetNotFound
		}
		startedAt := time.Now()
		result, err := verification.GetVerificationResult(ctx, resourceID)
		if err != nil {
			observeAssetChannelAlert(ctx, "asset_verification_get", modelName, channel, err)
			return dto.AssetGroupResponse{}, normalizeAssetAdapterError(ctx, "verification_get", modelName, channel, time.Since(startedAt), err)
		}
		status, err := verificationStatus(result, resourceID)
		if err != nil {
			return dto.AssetGroupResponse{}, err
		}
		verifiedID := assetProtocolID(protocol, result.GroupID)
		if status == "ready" {
			if strings.TrimSpace(verifiedID) == strings.TrimSpace(resourceID) {
				return dto.AssetGroupResponse{}, ErrAssetUpstreamError
			}
			if err := channel.RegisterCustomerGroup(userID, scope, model.AssetGroupSummary{ID: verifiedID}, resourceID); err != nil {
				return dto.AssetGroupResponse{}, ErrAssetLibraryUnavailable
			}
		}
		observeAssetChannelAlert(ctx, "asset_verification_get", modelName, channel, nil)
		return dto.AssetGroupResponse{
			Object:  "asset_group_verification",
			ID:      resourceID,
			Model:   modelName,
			GroupID: verifiedID,
			Status:  status,
		}, nil
	}
	groupAdapter, ok := adapter.(assetadapter.GroupAdapter)
	if !ok {
		return dto.AssetGroupResponse{}, ErrUnsupportedAssetOperation
	}
	var item *model.AssetGroupSummary
	if library == UpstreamAssets {
		item, err = model.OwnedGroupSummary(userID, scope, resourceID)
		if err != nil {
			return dto.AssetGroupResponse{}, ErrAssetLibraryUnavailable
		}
		if item == nil {
			return dto.AssetGroupResponse{}, ErrAssetNotFound
		}
	}
	startedAt := time.Now()
	result, err := groupAdapter.GetGroup(ctx, resourceID)
	if err != nil {
		observeAssetChannelAlert(ctx, "asset_group_get", modelName, channel, err)
		return dto.AssetGroupResponse{}, normalizeAssetAdapterError(ctx, "asset_group", modelName, channel, time.Since(startedAt), err)
	}
	if library == UpstreamAssets && assetProtocolID(protocol, result.ResourceID) != resourceID {
		return dto.AssetGroupResponse{}, ErrAssetUpstreamError
	}
	observeAssetChannelAlert(ctx, "asset_group_get", modelName, channel, nil)
	response := assetGroupResponse(protocol, modelName, resourceID, result)
	response.ProjectName = "default"
	response.Name, response.Description, response.GroupKind = result.Name, result.Description, model.AssetKindGeneral
	times := providerTimes(result.CreateTime, result.UpdateTime)
	if item != nil {
		response.Name, response.Description, response.GroupKind = item.Name, item.Description, item.GroupKind
		times = mergeAssetTimes(item.AssetTimes, times)
		if times != item.AssetTimes && model.RefreshAssetGroupTimes(userID, scope, resourceID, times) != nil {
			return dto.AssetGroupResponse{}, ErrAssetLibraryUnavailable
		}
	}
	response.CreateTime, response.UpdateTime = model.AssetTimestamp(times.ProviderCreateTime), model.AssetTimestamp(times.ProviderUpdateTime)
	return response, nil
}

func CheckAssetChannelConnectivity(ctx context.Context, channel *model.Channel) error {
	channel, adapter, err := assetAdapterWithAlert(channel, 0, "")
	if err != nil {
		return assetChannelConfigurationError(err)
	}
	connectivity, ok := adapter.(assetadapter.ConnectivityAdapter)
	if declared, hasDeclaration := adapter.(interface{ CanCheckConnectivity() bool }); hasDeclaration {
		ok = ok && declared.CanCheckConnectivity()
	}
	if !ok {
		return newChannelConnectivityError(
			ChannelConnectivityAssetUnsupported,
			"Read-only connectivity testing is not supported for this asset protocol.",
			ErrUnsupportedAssetOperation,
		)
	}
	err = connectivity.CheckConnectivity(ctx)
	observeAssetChannelAlert(ctx, "asset_probe", "", channel, err)
	if err != nil {
		return assetChannelUpstreamError(err)
	}
	return nil
}

func (library AssetLibrary) channelForModel(ctx context.Context, group, modelName string) (*model.Channel, error) {
	clienterrlog.Attach(ctx, clienterrlog.Report{Model: strings.TrimSpace(modelName)})
	if !asset_setting.Current().Enabled {
		return nil, ErrAssetLibraryUnavailable
	}
	modelName = strings.TrimSpace(modelName)
	if modelName == "" {
		return nil, ErrInvalidAssetRequest
	}
	channel, err := model.GetEnabledSeedanceChannel(group, modelName, 0)
	if err != nil {
		return nil, ErrAssetUpstreamUnavailable
	}
	if channel == nil {
		channel, err = model.GetEnabledMiniMaxChannel(group, modelName, 0)
		if err != nil {
			return nil, ErrAssetUpstreamUnavailable
		}
	}
	if channel == nil {
		catalog, catalogErr := model.GetConfiguredSeedancePublicModels()
		if catalogErr != nil {
			return nil, ErrAssetUpstreamUnavailable
		}
		for _, item := range catalog {
			if item.ModelName == modelName {
				return nil, ErrAssetUpstreamUnavailable
			}
		}
		return nil, ErrAssetModelNotFound
	}
	if library == HostedAssets {
		return channel, nil
	}
	protocol := channel.GetOtherSettings().AssetUpstreamProtocol
	if library != UpstreamAssets || channel.Type != constant.ChannelTypeSeedanceLink ||
		protocol == "" || protocol == dto.AssetUpstreamProtocolNone || protocol == dto.AssetUpstreamProtocolFunCloudHosted {
		return nil, ErrUnsupportedAssetOperation
	}
	clienterrlog.Attach(ctx, clienterrlog.Report{ChannelID: channel.Id, Protocol: string(protocol)})
	return channel, nil
}

// Resolve the channel and (for single-resource operations) its credential
// between two scope reads. Lists never need credentials or an upstream request.
func (library AssetLibrary) resolveAssetAccess(ctx context.Context, group, modelName string, userID int, needAdapter bool) (*model.Channel, assetadapter.Adapter, string, error) {
	if userID <= 0 {
		return nil, nil, "", ErrAssetNotFound
	}
	channel, err := library.channelForModel(ctx, group, modelName)
	if err != nil {
		return nil, nil, "", err
	}
	if library == HostedAssets {
		if !needAdapter {
			return channel, nil, "", nil
		}
		hosted := &model.Channel{Id: channel.Id}
		hosted.SetOtherSettings(dto.ChannelOtherSettings{AssetUpstreamProtocol: dto.AssetUpstreamProtocolFunCloudHosted})
		return hosted, newFunCloudHostedMaterialAdapter(userID, modelName, kitdto.PlatformHostedAssetMedia()), "", nil
	}
	protocol := channel.GetOtherSettings().AssetUpstreamProtocol
	scope, err := model.ChannelAssetReuseScope(channel.Id)
	if err != nil {
		return nil, nil, "", ErrAssetLibraryUnavailable
	}
	channel, err = model.GetEnabledSeedanceChannel(group, modelName, channel.Id)
	if err != nil || channel == nil || channel.GetOtherSettings().AssetUpstreamProtocol != protocol {
		return nil, nil, "", ErrAssetLibraryUnavailable
	}
	var adapter assetadapter.Adapter
	if needAdapter {
		channel, adapter, err = assetAdapterWithAlert(channel, userID, modelName)
		if err != nil {
			return nil, nil, "", err
		}
	}
	current, err := model.ChannelAssetReuseScope(channel.Id)
	if err != nil || current != scope {
		return nil, nil, "", ErrAssetLibraryUnavailable
	}
	return channel, adapter, scope, nil
}

func seedanceAssetAdapter(channel *model.Channel, userID int, modelName string) (assetadapter.Adapter, error) {
	return seedanceAssetAdapterWithRevision(channel, userID, modelName, nil, false)
}

func seedanceAssetAdapterWithRevision(channel *model.Channel, userID int, modelName string, revision *string, defaultGroup bool) (assetadapter.Adapter, error) {
	if channel == nil || channel.Type != constant.ChannelTypeSeedanceLink {
		return nil, ErrAssetUpstreamUnavailable
	}
	settings := channel.GetOtherSettings()
	if settings.AssetUpstreamProtocol == dto.AssetUpstreamProtocolNone && (!defaultGroup || settings.VideoUpstreamProtocol == "") {
		return nil, ErrAssetLibraryUnsupported
	}
	if !settings.AssetUpstreamProtocol.IsValid() {
		return nil, ErrAssetLibraryUnavailable
	}
	entry, err := seedanceplugin.Default.ActiveEntryFor(settings.VideoUpstreamProtocol)
	if err != nil || entry.Info.Configuration == nil {
		return nil, ErrAssetUpstreamUnavailable
	}
	if defaultGroup {
		if channel.SeedanceSave != nil && channel.SeedanceSave.Version != entry.Plugin.Meta.Version {
			return nil, model.ErrSeedanceSaveConflict
		}
		if protocol := entry.Info.Configuration.VideoImageAssetProtocol(string(settings.VideoUpstreamProtocol)); protocol != "" {
			settings.AssetUpstreamProtocol = dto.AssetUpstreamProtocol(protocol)
		}
		if settings.AssetUpstreamProtocol == dto.AssetUpstreamProtocolNone {
			return nil, ErrAssetLibraryUnsupported
		}
	}
	return seedanceAssetAdapterForEntry(channel, settings, entry, userID, modelName, revision)
}

func seedanceAssetAdapterForEntry(channel *model.Channel, settings dto.ChannelOtherSettings, entry *seedanceplugin.CompiledVersion, userID int, modelName string, revision *string) (assetadapter.Adapter, error) {
	var err error
	declaration := entry.Info.Configuration.Asset(string(settings.AssetUpstreamProtocol))
	if declaration == nil {
		return nil, ErrAssetLibraryUnavailable
	}
	if declaration.GroupPolicy == "hosted" {
		if settings.AssetUpstreamProtocol != dto.AssetUpstreamProtocolFunCloudHosted {
			return nil, ErrAssetLibraryUnavailable
		}
		return newFunCloudHostedMaterialAdapter(userID, modelName, kitdto.PlatformHostedAssetMedia()), nil
	}
	var key, assetKey string
	switch declaration.Credential {
	case "asset_key_pair":
		var credential *model.ChannelAssetCredential
		if channel.SeedanceSave != nil {
			credential = channel.SeedanceSave.ResolvedCredential
		}
		if credential == nil {
			credential, err = model.GetChannelAssetCredential(channel.Id)
		}
		if err != nil || credential == nil || strings.TrimSpace(credential.AccessKeyID) == "" || strings.TrimSpace(credential.SecretAccessKey) == "" {
			return nil, ErrAssetUpstreamUnavailable
		}
		key = strings.TrimSpace(credential.AccessKeyID) + "|" + strings.TrimSpace(credential.SecretAccessKey)
		assetKey = key
	case "channel":
		keys := channel.GetKeys()
		if channel.ChannelInfo.IsMultiKey || len(keys) != 1 || strings.TrimSpace(keys[0]) == "" {
			return nil, ErrAssetUpstreamUnavailable
		}
		key = strings.TrimSpace(keys[0])
	default:
		return nil, ErrAssetUpstreamUnavailable
	}
	httpClient, err := GetHttpClientWithProxy(channel.GetSetting().Proxy)
	if err != nil {
		return nil, err
	}
	adapter, err := assetadapter.NewPluginAssetAdapter(entry.Plugin, declaration, settings.AssetUpstreamProtocol, channel.GetBaseURL(), key, assetadapter.AssetLocation{
		Region: settings.AssetRegion, Project: settings.AssetProviderProject, Provider: settings.AssetProvider, VerificationMode: settings.AssetVerificationMode,
	}, httpClient)
	if err != nil {
		return nil, ErrAssetUpstreamUnavailable
	}
	if revision != nil {
		*revision = model.ChannelAlertRevisionWithAssetKey(channel, assetKey)
		if channelAlerts.enabled.Load() {
			adapter.SetResponseObserver(assetBalanceObserver(channel.Id, *revision, modelName))
		}
	}
	return adapter, nil
}

func validateAssetLookup(modelName, resourceID string) (string, string, error) {
	modelName = strings.TrimSpace(modelName)
	resourceID = strings.TrimSpace(resourceID)
	if modelName == "" || resourceID == "" {
		return "", "", ErrInvalidAssetRequest
	}
	return modelName, resourceID, nil
}

// JD uses the entire ID as an opaque value, including surrounding whitespace.
func assetProtocolID(protocol dto.AssetUpstreamProtocol, id string) string {
	if protocol == dto.AssetUpstreamProtocolJDCloud || protocol == dto.AssetUpstreamProtocolJDCloudRY {
		return id
	}
	return strings.TrimSpace(id)
}

func assetResponse(protocol dto.AssetUpstreamProtocol, modelName, fallbackID string, result assetadapter.AssetResult) dto.AssetResponse {
	resourceID := assetProtocolID(protocol, result.ResourceID)
	if resourceID == "" {
		resourceID = fallbackID
	}
	response := dto.AssetResponse{
		AssetGroupID: result.GroupID,
		Object:       "asset",
		ID:           resourceID,
		Model:        modelName,
		Status:       normalizeAssetStatus(result.Status),
		ErrorCode:    publicAssetErrorCode(result.ErrorCode),
	}
	if value := assetProtocolID(protocol, result.ReferenceValue); value != "" {
		if protocol != dto.AssetUpstreamProtocolJDCloud && protocol != dto.AssetUpstreamProtocolJDCloudRY {
			value = strings.TrimPrefix(value, "asset://")
		}
		response.Reference = "asset://" + value
	}
	if response.ErrorCode != "" {
		response.Error = "asset operation failed"
	}
	return response
}

func assetGroupResponse(protocol dto.AssetUpstreamProtocol, modelName, fallbackID string, result assetadapter.GroupResult) dto.AssetGroupResponse {
	resourceID := assetProtocolID(protocol, result.ResourceID)
	if resourceID == "" {
		resourceID = fallbackID
	}
	return dto.AssetGroupResponse{
		Object: "asset_group",
		ID:     resourceID,
		Model:  modelName,
		Status: normalizeAssetStatus(result.Status),
	}
}

// normalizeAssetAdapterError merges the controlled structured upstream diagnostic
// into the unified event (same source as the text log) and normalizes the error
// to the northbound contract error. Never records credentials, source URLs,
// signed URLs or raw upstream responses.
func normalizeAssetAdapterError(ctx context.Context, operation, modelName string, channel *model.Channel, elapsed time.Duration, err error) error {
	if err == nil {
		return nil
	}
	var limit *VerificationRateLimitError
	if errors.As(err, &limit) {
		return limit
	}
	if errors.Is(err, assetadapter.ErrVerificationSessionUnavailable) {
		return ErrVerificationSessionUnavailable
	}
	if errors.Is(err, ErrInvalidAssetRequest) || errors.Is(err, assetadapter.ErrVerificationRedirectRequired) {
		clienterrlog.Attach(ctx, clienterrlog.Report{Stage: "content_validation"})
		return ErrInvalidAssetRequest
	}
	if errors.Is(err, ErrTaskArtifactStoreDisabled) {
		attachAssetUpstreamDiag(ctx, "channel_resolution", "asset_upstream_unavailable", nil)
		return ErrAssetUpstreamUnavailable
	}
	if errors.Is(err, assetadapter.ErrAssetOperationUnsupported) {
		clienterrlog.Attach(ctx, clienterrlog.Report{Stage: "capability_check", Reason: "unsupported_asset_operation"})
		return ErrUnsupportedAssetOperation
	}
	// A failed H5 lookup is not evidence that a customer asset is missing.
	if assetadapter.IsUpstreamNotFound(err) && operation != "verification_create" && operation != "verification_get" {
		clienterrlog.Attach(ctx, clienterrlog.Report{Stage: "upstream_operation", Reason: "resource_not_found"})
		return ErrAssetNotFound
	}
	channelID := 0
	protocol := dto.AssetUpstreamProtocolNone
	if channel != nil {
		channelID = channel.Id
		protocol = channel.GetOtherSettings().AssetUpstreamProtocol
	}
	diagnosticText, _ := assetadapter.SafeUpstreamDiagnostic(err)
	if fields, ok := assetadapter.UpstreamDiagnosticFields(err); ok {
		reason := assetUpstreamReasonFromClass(fields.Class)
		detail := map[string]string{
			"operation":      operation,
			"upstream_stage": fields.Stage,
		}
		if fields.StatusCode > 0 {
			detail["upstream_status"] = strconv.Itoa(fields.StatusCode)
		}
		if fields.ProviderCode != "" {
			detail["provider_code"] = fields.ProviderCode
		}
		attachAssetUpstreamDiag(ctx, "upstream_operation", reason, detail)
		logger.LogWarn(ctx, fmt.Sprintf("Seedance asset failed: operation=%s model=%s channel_id=%d protocol=%s elapsed_ms=%d %s",
			operation, modelName, channelID, protocol, elapsed.Milliseconds(), diagnosticText))
	} else {
		attachAssetUpstreamDiag(ctx, "upstream_operation", "asset_upstream_error", map[string]string{"operation": operation})
		logger.LogWarn(ctx, fmt.Sprintf("Seedance asset failed: operation=%s model=%s channel_id=%d protocol=%s elapsed_ms=%d class=unclassified", operation, modelName, channelID, protocol, elapsed.Milliseconds()))
	}
	return ErrAssetUpstreamError
}

func normalizeAssetStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "active", "ready", "success", "succeeded", "approved", "verified", "completed":
		return "ready"
	case "failed", "rejected", "expired", "cancelled", "canceled":
		return "failed"
	default:
		return "processing"
	}
}

func publicAssetErrorCode(providerCode string) string {
	if strings.TrimSpace(providerCode) == "" {
		return ""
	}
	return "upstream_asset_failed"
}

func validProviderURL(value string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil {
		return nil, errors.New("provider verification URL is invalid")
	}
	return parsed, nil
}
