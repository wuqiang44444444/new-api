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
	c.JSON(http.StatusOK, gin.H{"object": "list", "data": rows, "page": f.Page, "page_size": f.PageSize, "total": total})
}

func listAssetGroupsAction(c *gin.Context, publicModel string, input map[string]string) {
	page, hasPage := input["PageNumber"]
	size, hasSize := input["PageSize"]
	f := model.AssetGroupListFilter{Page: assetPage(page, hasPage, 1), PageSize: assetPage(size, hasSize, 20), Name: input["Name"]}
	types := map[string]string{model.AssetKindGeneral: "AIGC", model.AssetKindRealPerson: "RealPerson"}
	if kind, provided := input["GroupType"]; provided {
		for key, label := range types {
			if kind == label {
				f.GroupKind = key
			}
		}
		if f.GroupKind == "" {
			writeAssetServiceError(c, service.ErrInvalidAssetRequest)
			return
		}
	}
	rows, total, err := service.UpstreamAssets.ListAssetGroups(c.Request.Context(), assetRequestGroup(c), c.GetInt("id"), publicModel, f)
	if err != nil {
		writeAssetServiceError(c, err)
		return
	}
	items := make([]gin.H, 0, len(rows))
	for _, row := range rows {
		items = append(items, gin.H{"Id": row.ID, "Name": row.Name, "Description": row.Description, "GroupType": types[row.GroupKind], "CreatedAt": row.CreatedAt})
	}
	c.JSON(http.StatusOK, gin.H{"ResponseMetadata": assetActionMetadata(c, "ListAssetGroups"), "Result": gin.H{"Items": items, "PageNumber": f.Page, "PageSize": f.PageSize, "TotalCount": total}})
}
