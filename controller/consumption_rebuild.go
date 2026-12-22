package controller

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func RebuildConsumptionDay(c *gin.Context) {
	if c.GetInt("role") != common.RoleRootUser || c.GetInt("id") <= 0 {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	var body map[string]string
	// A date-only object has no commas. Reject repeated date keys before
	// map decoding can silently select the last one.
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 1024))
	if err != nil || c.Request.URL.RawQuery != "" || bytes.ContainsRune(raw, ',') || common.Unmarshal(raw, &body) != nil || len(body) != 1 {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	day, err := time.ParseInLocation(time.DateOnly, body["date"], model.UsageAnalyticsZone())
	if err != nil {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	job, err := model.SubmitConsumptionRebuild(c.Request.Context(), c.GetInt("id"), day.Unix())
	switch {
	case errors.Is(err, model.ErrConsumptionScope):
		c.AbortWithStatus(http.StatusForbidden)
	case errors.Is(err, model.ErrConsumptionChanged):
		c.AbortWithStatus(http.StatusConflict)
	case err != nil:
		c.AbortWithStatus(http.StatusServiceUnavailable)
	default:
		c.JSON(http.StatusAccepted, gin.H{"success": true, "data": job})
	}
}
