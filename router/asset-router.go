package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-gonic/gin"
)

func SetAssetRouter(router *gin.Engine) {
	router.POST("/", middleware.RouteTag("asset"), controller.AssetActionResponse, middleware.ModelTokenAuth(), controller.AssetAction)

	router.GET("/v1/asset-preview", middleware.RouteTag("asset"), controller.AssetPreview)
	router.HEAD("/v1/asset-preview", middleware.RouteTag("asset"), controller.AssetPreview)

	assets := router.Group("/v1")
	assets.Use(middleware.RouteTag("asset"), middleware.ModelTokenAuth())
	{
		assets.POST("/assets", controller.CreateAsset)
		assets.GET("/assets", middleware.CustomerContractAssetAccess(), controller.ListHostedAssets)
		assets.GET("/assets/:asset_id", middleware.CustomerContractAssetAccess(), controller.GetAsset)
		assets.PATCH("/assets/:asset_id", controller.UpdateAsset)
		assets.DELETE("/assets/:asset_id", middleware.CustomerContractAssetAccess(), controller.DeleteAsset)
		assets.POST("/asset-groups", controller.CreateAssetGroup)
		assets.GET("/asset-groups", middleware.CustomerContractAssetAccess(), controller.ListHostedAssetGroups)
		assets.GET("/asset-groups/:group_id", middleware.CustomerContractAssetAccess(), controller.GetAssetGroup)
	}
}
