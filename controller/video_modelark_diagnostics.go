package controller

import (
	"github.com/QuantumNous/new-api/clienterrlog"
	"github.com/gin-gonic/gin"
)

func attachVideoDeliveryError(c *gin.Context, reason, code string) {
	clienterrlog.Attach(c.Request.Context(), clienterrlog.Report{
		Stage:      "video_delivery",
		Reason:     reason,
		PublicCode: code,
		Protocol:   "modelark_v3",
	})
}
