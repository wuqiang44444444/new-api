package controller

import (
	"context"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func ConsumptionDiagnostics(c *gin.Context) {
	result, err := model.ConsumptionDiagnostics(c.Request.Context())
	if err != nil {
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}
	common.ApiSuccess(c, result)
}

func ConsumptionReceipts(binding bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		var f model.ConsumptionFilter
		if c.ShouldBindQuery(&f) != nil {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		var request *service.HistoricalUpstreamUsageBindingRequest
		if binding {
			request = &service.HistoricalUpstreamUsageBindingRequest{}
			if common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 256<<10), request) != nil {
				c.AbortWithStatus(http.StatusBadRequest)
				return
			}
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 50*time.Second)
		defer cancel()
		n, missing, err := service.RecordConsumptionReceipts(ctx, c.GetInt("id"), f, request)
		if err != nil {
			c.AbortWithStatus(http.StatusConflict)
			return
		}
		common.ApiSuccess(c, gin.H{"recorded": n, "not_found": missing})
	}
}
