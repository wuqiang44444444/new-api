package controller

import (
	"net/http"
	"net/url"
	"slices"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func ListHostedAssetGroups(c *gin.Context) {
	q, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil {
		writeAssetServiceError(c, service.ErrInvalidAssetRequest)
		return
	}
	for k, v := range q {
		if len(v) != 1 || !slices.Contains([]string{"model", "name", "group_kind", "page", "page_size"}, k) {
			writeAssetServiceError(c, service.ErrInvalidAssetRequest)
			return
		}
	}
	f := model.AssetGroupListFilter{Page: assetPage(q.Get("page"), q.Has("page"), 1), PageSize: assetPage(q.Get("page_size"), q.Has("page_size"), 20), Name: q.Get("name"), GroupKind: q.Get("group_kind")}
	rows, total, err := service.HostedAssets.ListAssetGroups(c.Request.Context(), assetRequestGroup(c), c.GetInt("id"), q.Get("model"), f)
	if err != nil {
		writeAssetServiceError(c, err)
		return
	}
	type hostedGroup struct {
		model.AssetGroupSummary
		hostedAssetDates
	}
	data := make([]hostedGroup, 0, len(rows))
	for _, row := range rows {
		data = append(data, hostedGroup{row, hostedDates(row.AssetTimes, 0)})
	}
	c.JSON(http.StatusOK, gin.H{"object": "list", "data": data, "page": f.Page, "page_size": f.PageSize, "total": total})
}

func listAssetGroupsAction(c *gin.Context, publicModel string, f model.AssetGroupListFilter) {
	rows, total, err := service.UpstreamAssets.ListAssetGroups(c.Request.Context(), assetRequestGroup(c), c.GetInt("id"), publicModel, f)
	if err != nil {
		writeAssetServiceError(c, err)
		return
	}
	items := make([]gin.H, 0, len(rows))
	for _, row := range rows {
		out := gin.H{"Id": row.ID, "Name": row.Name, "Description": row.Description, "GroupType": actionGroupType(row.GroupKind), "CreatedAt": actionCreatedAt(row.CreatedAt)}
		addActionTimes(out, model.AssetTimestamp(row.ProviderCreateTime), model.AssetTimestamp(row.ProviderUpdateTime), "")
		items = append(items, out)
	}
	c.JSON(http.StatusOK, gin.H{"ResponseMetadata": assetActionMetadata(c, "ListAssetGroups"), "Result": gin.H{"Items": items, "PageNumber": f.Page, "PageSize": f.PageSize, "TotalCount": total}})
}
