package controller

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func assetPage(value string, provided bool, fallback int) int {
	if !provided {
		return fallback
	}
	n, err := strconv.ParseUint(value, 10, 31)
	if err != nil {
		return 0
	}
	return int(n)
}

func ListHostedAssets(c *gin.Context) {
	q, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil {
		writeAssetServiceError(c, service.ErrInvalidAssetRequest)
		return
	}
	for k, v := range q {
		if len(v) != 1 || !slices.Contains([]string{"model", "name", "asset_group_id", "media_type", "status", "page", "page_size"}, k) {
			writeAssetServiceError(c, service.ErrInvalidAssetRequest)
			return
		}
	}
	f := model.AssetListFilter{Page: assetPage(q.Get("page"), q.Has("page"), 1), PageSize: assetPage(q.Get("page_size"), q.Has("page_size"), 20),
		Name: q.Get("name"), GroupID: q.Get("asset_group_id"), MediaType: q.Get("media_type"), Status: q.Get("status")}
	items, total, err := service.HostedAssets.ListAssets(c.Request.Context(), assetRequestGroup(c), c.GetInt("id"), q.Get("model"), f)
	if err != nil {
		writeAssetServiceError(c, err)
		return
	}
	type hostedItem struct {
		model.AssetSummary
		hostedAssetDates
		Reference string `json:"reference"`
	}
	data := make([]hostedItem, 0, len(items))
	for _, item := range items {
		data = append(data, hostedItem{item, hostedDates(item.AssetTimes, item.LastInferenceTime), "asset://" + item.ID})
	}
	c.JSON(http.StatusOK, gin.H{"object": "list", "data": data, "page": f.Page, "page_size": f.PageSize, "total": total})
}

var actionAssetStatuses = map[string]string{"ready": "Active", "failed": "Failed", "processing": "Processing"}
var actionAssetTypes = map[string]string{"image": "Image", "audio": "Audio", "video": "Video"}

func listAssetAction(c *gin.Context, publicModel string, f model.AssetListFilter) {
	items, total, err := service.UpstreamAssets.ListAssets(c.Request.Context(), assetRequestGroup(c), c.GetInt("id"), publicModel, f)
	if err != nil {
		writeAssetServiceError(c, err)
		return
	}
	data := make([]gin.H, 0, len(items))
	for _, item := range items {
		row := gin.H{"Id": item.ID, "Name": item.Name, "AssetType": actionAssetTypes[item.MediaType], "Status": actionAssetStatuses[item.Status], "CreatedAt": actionCreatedAt(item.CreatedAt)}
		addActionTimes(row, model.AssetTimestamp(item.ProviderCreateTime), model.AssetTimestamp(item.ProviderUpdateTime), model.AssetTimestamp(item.LastInferenceTime))
		if item.Status == "failed" && item.FailedWithError {
			row["Error"] = gin.H{"Code": "upstream_asset_failed", "Message": "asset operation failed"}
		}
		if item.GroupID != "" {
			row["GroupId"] = item.GroupID
		}
		data = append(data, row)
	}
	c.JSON(http.StatusOK, gin.H{"ResponseMetadata": assetActionMetadata(c, "ListAssets"), "Result": gin.H{"Items": data, "PageNumber": f.Page, "PageSize": f.PageSize, "TotalCount": total}})
}
