package controller

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func respondCustomerStatementDownload(c *gin.Context, job *model.CustomerExportJob) {
	parts := c.Request.URL.Query()["part"]
	if len(parts) != 1 {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	part, err := strconv.Atoi(parts[0])
	if err != nil || part < 0 {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	artifact := job.DecodeArtifact()
	if job.Status == model.CustomerExportJobStatusExpired ||
		job.Status == model.CustomerExportJobStatusSucceeded &&
			(artifact == nil || min(artifact.ExpiresAt, job.ExpiresAt) <= common.GetTimestamp()) {
		c.AbortWithStatus(http.StatusGone)
		return
	}
	file, err := service.CustomerStatementDownloadFile(c.Request.Context(), c.GetInt("id"), job, part)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrCustomerExportStorageUnavailable):
			c.AbortWithStatus(http.StatusServiceUnavailable)
		case errors.Is(err, model.ErrConsumptionChanged):
			c.AbortWithStatus(http.StatusGone)
		default:
			c.AbortWithStatus(http.StatusForbidden)
		}
		return
	}
	deadline := min(artifact.ExpiresAt, job.ExpiresAt)
	ttl := min(time.Duration(deadline-common.GetTimestamp())*time.Second, customerExportDownloadTTL)
	if ttl <= 0 {
		c.AbortWithStatus(http.StatusGone)
		return
	}
	name := job.DownloadNamesAt(artifact, "", time.Now())[part]
	address, expiresAt, err := service.PresignCustomerStatementFile(file, ttl, artifact.StoreIdentity, name)
	if err != nil {
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}
	if expiresAt > deadline {
		c.AbortWithStatus(http.StatusGone)
		return
	}
	c.Header("Cache-Control", "no-store")
	common.ApiSuccess(c, gin.H{
		"files": []gin.H{{
			"file_name": name, "url": address, "expires_at": expiresAt,
			"size_bytes": file.SizeBytes, "line_count": file.LineCount, "sha256": file.Sha256,
		}},
		"generated_at": artifact.GeneratedAt,
	})
}
