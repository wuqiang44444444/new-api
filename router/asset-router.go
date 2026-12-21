package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-gonic/gin"
)

func SetAssetRouter(router *gin.Engine) {
	assets := router.Group("/v1")
	assets.Use(middleware.RouteTag("asset"), middleware.ModelTokenAuth(), middleware.CustomerContractAssetAccess())
	{
		assets.GET("/assets", middleware.TokenModelAccessFromQuery(), controller.ListAssets)
		assets.GET("/asset-groups", middleware.TokenModelAccessFromQuery(), controller.ListAssetGroups)
		assets.POST("/assets", middleware.TokenModelAccess(), controller.CreateAsset)
		assets.GET("/assets/:asset_id", middleware.TokenModelAccessFromQuery(), controller.GetAsset)
		assets.PATCH("/assets/:asset_id", middleware.TokenModelAccess(), controller.UpdateAsset)
		assets.DELETE("/assets/:asset_id", middleware.TokenModelAccessFromQuery(), controller.DeleteAsset)
		assets.POST("/asset-groups", middleware.TokenModelAccess(), controller.CreateAssetGroup)
		assets.GET("/asset-groups/:group_id", middleware.TokenModelAccessFromQuery(), controller.GetAssetGroup)
	}
}
