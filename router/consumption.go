package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
)

func registerConsumptionRoutes(api *gin.RouterGroup) {
	r := model.ScheduledConsumptionReader()
	billing := api.Group("/billing", middleware.DisableCache())
	self := billing.Group("", middleware.UserAuth())
	admin := billing.Group("/admin", middleware.AdminAuth())
	for _, route := range []struct {
		group      *gin.RouterGroup
		path, view string
	}{
		{self, "/consumption", "self"}, {admin, "/consumption", "admin"}, {admin, "/upstream", "upstream"},
	} {
		route.group.GET(route.path, controller.ConsumptionReport(r, route.view))
		route.group.POST(route.path+"/exports", controller.ConsumptionExport(r, route.view))
	}
	self.GET("/exports", controller.ListSelfCustomerExports)
	self.POST("/exports", controller.CreateSelfCustomerExport)
	adminJobs := admin.Group("/customer-exports", func(c *gin.Context) { c.Set("admin_exports", true) })
	adminJobs.POST("", controller.CreateAdminCustomerExport)
	adminJobs.GET("", controller.ListSelfCustomerExports)
	for _, jobs := range []*gin.RouterGroup{self.Group("/exports"), adminJobs} {
		jobs.GET("/:job_id", controller.GetSelfCustomerExport)
		jobs.POST("/:job_id/cancel", controller.CancelSelfCustomerExport)
		jobs.GET("/:job_id/download", controller.DownloadSelfCustomerExport)
	}
	registerArkPrefixCacheBillingRoute(admin)
	admin.GET("/host-names", controller.ConsumptionHostNames)
	admin.PUT("/host-names", middleware.RequirePermission(authz.ChannelWrite), controller.SaveConsumptionHostName)
	admin.GET("/channel-config", controller.GetAdminChannelBillingConfig)
	admin.PUT("/channel-name", controller.PutAdminChannelBillingName)
	// Channel discounts stay managed here; consumption reports never apply them.
	admin.PUT("/upstream-discounts", controller.PutAdminProviderBillingDiscount)
	admin.POST("/reports/rebuild", middleware.RootAuth(), controller.RebuildConsumptionDay)
	admin.GET("/reports/diagnostics", middleware.RootAuth(), controller.ConsumptionDiagnostics)
	admin.POST("/upstream-cancellations/sync", controller.ConsumptionReceipts(false))
	admin.POST("/upstream-cancellations/bindings", middleware.RootAuth(), controller.ConsumptionReceipts(true))
}
