package controller

import (
	"net/http"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// Only project fields from the public asset service, never a provider envelope.
func AssetAction(c *gin.Context) {
	action, fields := dto.ParseAssetActionQuery(c.Request.URL.RawQuery)
	if action == "" {
		assetAPIError(c, http.StatusBadRequest, "invalid_request", i18n.T(c, i18n.MsgAssetActionUnsupported))
		return
	}
	storage, err := common.GetBodyStorage(c)
	if common.IsRequestBodyTooLargeError(err) {
		assetAPIError(c, http.StatusRequestEntityTooLarge, "invalid_request", i18n.T(c, i18n.MsgAssetActionTooLarge))
		return
	}
	if err != nil {
		writeAssetServiceError(c, service.ErrInvalidAssetRequest)
		return
	}
	raw, err := storage.Bytes()
	if err != nil || !gjson.ValidBytes(raw) {
		writeAssetServiceError(c, service.ErrInvalidAssetRequest)
		return
	}
	// Reject duplicate keys and explicit nulls before normalizing list filters.
	body := gjson.ParseBytes(raw)
	input := make(map[string]string, len(fields))
	valid := body.IsObject()
	body.ForEach(func(key, value gjson.Result) bool {
		_, duplicate := input[key.Str]
		if duplicate || !slices.Contains(fields, key.Str) {
			valid = false
			return false
		}
		switch key.Str {
		case "PageNumber", "PageSize", "MaxResults":
			valid = value.Type == gjson.Number
			input[key.Str] = value.Raw
		case "Filter":
			valid = value.IsObject()
			input[key.Str] = value.Raw
		default:
			valid = value.Type == gjson.String
			input[key.Str] = value.Str
		}
		return valid
	})
	if !valid {
		writeAssetServiceError(c, service.ErrInvalidAssetRequest)
		return
	}
	publicModel := strings.TrimSpace(input["Model"])
	if publicModel == "" || strings.Contains(publicModel, ",") {
		assetAPIError(c, http.StatusBadRequest, "invalid_request", i18n.T(c, i18n.MsgAssetActionModel))
		return
	}
	if !middleware.AuthorizeAssetModel(c, publicModel) {
		return
	}

	ctx, group, userID := c.Request.Context(), assetRequestGroup(c), c.GetInt("id")
	var asset dto.AssetResponse
	var assetGroup dto.AssetGroupResponse
	switch action {
	case "ListAssetGroups", "ListAssets":
		list, ok := parseUpstreamList(action, input)
		if !ok {
			writeAssetServiceError(c, service.ErrInvalidAssetRequest)
			return
		}
		if action == "ListAssetGroups" {
			listAssetGroupsAction(c, publicModel, list.groups)
		} else {
			listAssetAction(c, publicModel, list.assets)
		}
		return
	case "CreateAssetGroup":
		if kind, provided := input["GroupType"]; provided && kind != "AIGC" {
			writeAssetServiceError(c, service.ErrInvalidAssetRequest)
			return
		}
		assetGroup, err = service.UpstreamAssets.CreateAssetGroup(ctx, group, userID, dto.CreateAssetGroupRequest{
			Model: publicModel, GroupKind: model.AssetKindGeneral, Name: input["Name"], Description: input["Description"],
		})
	case "GetAssetGroup":
		assetGroup, err = service.UpstreamAssets.GetAssetGroup(ctx, group, userID, publicModel, input["Id"], false)
	case "CreateAsset":
		kind := model.AssetKindGeneral
		if k, ok := input["AssetKind"]; ok {
			if k == "RealPerson" {
				kind = model.AssetKindRealPerson
			} else if k != "General" {
				writeAssetServiceError(c, service.ErrInvalidAssetRequest)
				return
			}
		}
		media := map[string]string{"Image": "image", "Audio": "audio", "Video": "video"}
		asset, err = service.UpstreamAssets.CreateAsset(ctx, group, userID, dto.CreateAssetRequest{
			Model: publicModel, AssetKind: kind, MediaType: media[input["AssetType"]],
			Name: input["Name"], AssetGroupID: input["GroupId"], Source: dto.AssetSource{Type: "url", URL: input["URL"]},
		})
	case "CreateVisualValidateSession":
		assetGroup, err = service.UpstreamAssets.CreateAssetGroup(ctx, group, userID, dto.CreateAssetGroupRequest{
			Model: publicModel, GroupKind: model.AssetKindRealPerson, RedirectURL: input["CallbackURL"],
		})
	case "GetVisualValidateResult":
		assetGroup, err = service.UpstreamAssets.GetAssetGroup(ctx, group, userID, publicModel, input["BytedToken"], true)
	case "UpdateAsset":
		asset, err = service.UpstreamAssets.UpdateAsset(ctx, group, userID, input["Id"], dto.UpdateAssetRequest{Model: publicModel, Name: input["Name"]})
	case "DeleteAsset":
		err = service.UpstreamAssets.DeleteAsset(ctx, group, userID, publicModel, input["Id"])
	case "GetAsset":
		asset, err = service.UpstreamAssets.GetAsset(ctx, group, userID, publicModel, input["Id"])
	}
	if err != nil {
		writeAssetServiceError(c, err)
		return
	}
	result := gin.H{"Id": asset.ID}
	statuses := actionAssetStatuses
	switch action {
	case "CreateVisualValidateSession":
		result = gin.H{"BytedToken": assetGroup.ID, "H5Link": assetGroup.VerificationURL}
		if assetGroup.ExpiresAt != 0 {
			result["ExpiresAt"] = assetGroup.ExpiresAt
		}
	case "GetVisualValidateResult":
		result = gin.H{"Status": statuses[assetGroup.Status]}
		if assetGroup.GroupID != "" {
			result["GroupId"] = assetGroup.GroupID
		}
	case "DeleteAsset":
		result = gin.H{}
	case "CreateAssetGroup":
		result["Id"] = assetGroup.ID
	case "GetAssetGroup":
		result = gin.H{"Id": assetGroup.ID, "Name": assetGroup.Name, "Description": assetGroup.Description, "GroupType": actionGroupType(assetGroup.GroupKind)}
		addActionTimes(result, assetGroup.CreateTime, assetGroup.UpdateTime, "")
	case "GetAsset":
		result["Status"] = statuses[asset.Status]
		result["Name"] = asset.Name
		result["AssetType"] = actionAssetTypes[asset.MediaType]
		addActionTimes(result, asset.CreateTime, asset.UpdateTime, asset.LastInferenceTime)
		if asset.URL != "" {
			c.Header("Cache-Control", "private, no-store")
			result["URL"] = asset.URL
		}
		if asset.AssetGroupID != "" {
			result["GroupId"] = asset.AssetGroupID
		}
		if asset.Status == "ready" && asset.Reference != "" {
			result["Reference"] = asset.Reference
		}
		if asset.ErrorCode != "" {
			result["Error"] = gin.H{"Code": asset.ErrorCode, "Message": asset.Error}
		}
	}
	c.JSON(http.StatusOK, gin.H{"ResponseMetadata": assetActionMetadata(c, action), "Result": result})
}

func assetActionMetadata(c *gin.Context, action string) gin.H {
	meta := gin.H{"RequestId": c.GetString(common.RequestIdKey), "Version": dto.AssetActionVersion}
	if action != "" {
		meta["Action"] = action
	}
	return meta
}

// The shared token, contract and asset handlers emit one JSON error. Translate
// that public error only on this route, preserving HTTP status and headers.
type assetActionWriter struct {
	gin.ResponseWriter
	ctx *gin.Context
}

func AssetActionResponse(c *gin.Context) {
	original := c.Writer
	c.Writer = &assetActionWriter{ResponseWriter: original, ctx: c}
	defer func() { c.Writer = original }()
	c.Next()
}

func (w *assetActionWriter) Write(data []byte) (int, error) {
	if w.Status() < http.StatusBadRequest {
		return w.ResponseWriter.Write(data)
	}
	var response struct {
		Error struct{ Code, Message string }
	}
	if common.Unmarshal(data, &response) != nil || response.Error.Message == "" {
		response.Error.Message = http.StatusText(w.Status())
	}
	if response.Error.Code == "" {
		response.Error.Code = http.StatusText(w.Status())
	}
	action, _ := dto.ParseAssetActionQuery(w.ctx.Request.URL.RawQuery)
	meta := assetActionMetadata(w.ctx, action)
	meta["Error"] = response.Error
	out, err := common.Marshal(gin.H{"ResponseMetadata": meta})
	if err != nil {
		return 0, err
	}
	_, err = w.ResponseWriter.Write(out)
	return len(data), err
}
