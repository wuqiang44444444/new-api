package controller

import (
	"errors"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func ConsumptionHostNames(c *gin.Context) {
	names, err := model.ConsumptionHostNames(c.Request.Context())
	if err != nil {
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}
	common.ApiSuccess(c, names)
}

func SaveConsumptionHostName(c *gin.Context) {
	var input struct {
		Host string  `json:"host"`
		Name *string `json:"name"`
	}
	if common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 4096), &input) != nil || input.Name == nil {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	err := model.SaveConsumptionHostName(c.Request.Context(), c.GetInt("id"), input.Host, *input.Name)
	if errors.Is(err, model.ErrConsumptionScope) {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	if err != nil {
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}
	common.ApiSuccess(c, true)
}
