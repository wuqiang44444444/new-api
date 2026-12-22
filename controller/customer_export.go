package controller

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// 客户导出控制台接口（10.3）：创建、列表、详情、取消、下载。每一步都重新
// 校验发起人；管理员接口另校验目标客户。列表、详情和进度只读任务小表，
// 不重新扫描日志；下载签发短时地址，签名 URL 不落日志。

type customerExportHttpRequest struct {
	JobType           string `json:"job_type"`
	StartTimestamp    int64  `json:"start_timestamp"`
	EndTimestamp      int64  `json:"end_timestamp"`
	LogTypes          []int  `json:"log_types,omitempty"`
	TokenId           *int   `json:"token_id,omitempty"`
	ChannelId         *int   `json:"channel_id,omitempty"`
	TokenName         string `json:"token_name,omitempty"`
	Group             string `json:"group,omitempty"`
	RequestId         string `json:"request_id,omitempty"`
	UpstreamRequestId string `json:"upstream_request_id,omitempty"`
	Username          string `json:"username,omitempty"`
	ModelName         string `json:"model_name,omitempty"`
	BillingMode       string `json:"billing_mode,omitempty"`
	Language          string `json:"language,omitempty"`
}

func parseCustomerExportRequest(c *gin.Context) (service.CustomerExportRequest, bool) {
	var request customerExportHttpRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		common.ApiErrorMsg(c, "invalid export request")
		return service.CustomerExportRequest{}, false
	}
	if request.JobType != model.CustomerExportJobTypeUsageLogs {
		c.AbortWithStatus(http.StatusBadRequest)
		return service.CustomerExportRequest{}, false
	}
	return service.CustomerExportRequest{
		JobType:           request.JobType,
		StartTimestamp:    request.StartTimestamp,
		EndTimestamp:      request.EndTimestamp,
		LogTypes:          request.LogTypes,
		TokenId:           request.TokenId,
		ChannelId:         request.ChannelId,
		TokenName:         request.TokenName,
		Group:             request.Group,
		RequestId:         request.RequestId,
		UpstreamRequestId: request.UpstreamRequestId,
		Username:          request.Username,
		ModelName:         request.ModelName,
		BillingMode:       request.BillingMode,
		Language:          request.Language,
	}, true
}

func CreateSelfCustomerExport(c *gin.Context) {
	request, ok := parseCustomerExportRequest(c)
	if !ok {
		return
	}
	request.ChannelId = nil
	request.UpstreamRequestId = ""
	job, err := service.SubmitCustomerExportJob(c.GetInt("id"), c.GetInt("id"), request)
	if err != nil {
		respondCustomerExportError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"success": true, "message": "", "data": customerExportView(c, job)})
}

func CreateAdminCustomerExport(c *gin.Context) {
	request, ok := parseCustomerExportRequest(c)
	if !ok {
		return
	}
	var userId int
	var err error
	if raw := c.Query("user_id"); raw != "" {
		userId, err = strconv.Atoi(raw)
	} else if username := strings.TrimSpace(c.Query("username")); username != "" {
		userId, err = model.ResolveCustomerExportUserId(c.Request.Context(), username)
	}
	if err != nil || userId <= 0 {
		common.ApiErrorMsg(c, "invalid user_id")
		return
	}
	if err := model.CheckCustomerExportTarget(c.Request.Context(), userId, request.StartTimestamp, request.EndTimestamp); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "user not found"})
			return
		}
		respondCustomerExportError(c, err)
		return
	}
	job, err := service.SubmitCustomerExportJob(c.GetInt("id"), userId, request)
	if err != nil {
		respondCustomerExportError(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"success": true, "message": "", "data": customerExportView(c, job)})
}

func ListSelfCustomerExports(c *gin.Context) {
	page, pageSize, ok := parseBillingPage(c)
	if !ok {
		return
	}
	jobs, total, err := model.ListScopedCustomerExports(c.Request.Context(), c.GetInt("id"), page, pageSize, c.GetBool("admin_exports"))
	if err != nil {
		respondCustomerExportError(c, err)
		return
	}
	views := make([]model.CustomerExportJobView, 0, len(jobs))
	for _, job := range jobs {
		views = append(views, customerExportView(c, job))
	}
	common.ApiSuccess(c, gin.H{"items": views, "total": total, "page": page, "page_size": pageSize})
}

func GetSelfCustomerExport(c *gin.Context) {
	job, ok := loadOwnedCustomerExport(c)
	if !ok {
		return
	}
	common.ApiSuccess(c, customerExportView(c, job))
}

func CancelSelfCustomerExport(c *gin.Context) {
	job, ok := loadOwnedCustomerExport(c)
	if !ok {
		return
	}
	job, err := model.CancelCustomerExportJob(job.JobID, c.GetInt("id"))
	if err != nil {
		respondCustomerExportError(c, err)
		return
	}
	common.ApiSuccess(c, customerExportView(c, job))
}

func customerExportView(c *gin.Context, job *model.CustomerExportJob) model.CustomerExportJobView {
	view := job.ToView()
	if !c.GetBool("admin_exports") || c.GetInt("role") < common.RoleAdminUser {
		view.Filters.ChannelId = nil
		view.Filters.UpstreamRequestId = ""
	}
	return view
}

// DownloadSelfCustomerExport 在下载前重新鉴权并签发短时地址；地址有效期
// 不超过产物剩余有效期。签名 URL 只出现在本次响应中。
func DownloadSelfCustomerExport(c *gin.Context) {
	job, ok := loadOwnedCustomerExport(c)
	if !ok {
		return
	}
	if filters, err := job.DecodeFilters(); err == nil && filters.Statement != nil {
		respondCustomerStatementDownload(c, job)
		return
	}
	var part *int
	if parts, present := c.Request.URL.Query()["part"]; present {
		if len(parts) != 1 {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		index, err := strconv.Atoi(parts[0])
		if err != nil || index < 0 {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		part = &index
	}
	if err := service.CheckConsumptionDownloadPart(c.Request.Context(), c.GetInt("id"), job, part); err != nil {
		if errors.Is(err, service.ErrCustomerExportStorageUnavailable) {
			c.AbortWithStatus(http.StatusServiceUnavailable)
			return
		}
		if errors.Is(err, model.ErrConsumptionChanged) {
			c.AbortWithStatus(http.StatusGone)
			return
		}
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	respondCustomerExportDownload(c, job, part)
}

func loadOwnedCustomerExport(c *gin.Context) (*model.CustomerExportJob, bool) {
	jobID := strings.TrimSpace(c.Param("job_id"))
	if jobID == "" {
		common.ApiErrorMsg(c, "invalid job id")
		return nil, false
	}
	job, err := model.GetCustomerExportJobForOwner(jobID, c.GetInt("id"))
	if err != nil {
		respondCustomerExportError(c, err)
		return nil, false
	}
	if job.JobType != model.CustomerExportJobTypeUsageLogs && job.JobType != model.CustomerExportJobTypeConsumption || !c.GetBool("admin_exports") && !job.SelfExport() {
		respondCustomerExportError(c, model.ErrCustomerExportNotFound)
		return nil, false
	}
	return job, true
}

func respondCustomerExportDownload(c *gin.Context, job *model.CustomerExportJob, part *int) {
	if job.Status != model.CustomerExportJobStatusSucceeded || job.ExpiresAt <= 0 || job.ExpiresAt <= common.GetTimestamp() {
		common.ApiErrorMsg(c, "export file is no longer available")
		return
	}
	artifact := job.DecodeArtifact()
	if artifact == nil || len(artifact.Files) == 0 {
		common.ApiSuccess(c, gin.H{"files": []any{}, "empty_result": true, "generated_at": artifactGeneratedAt(artifact)})
		return
	}
	deadline := min(artifact.ExpiresAt, job.ExpiresAt)
	first, end := 0, len(artifact.Files)
	if part != nil {
		first, end = *part, *part+1
	}
	label := ""
	if job.JobType == model.CustomerExportJobTypeUsageLogs {
		label = model.CustomerDownloadLabel(c.Request.Context(), job.TargetUserId)
	}
	filenames := job.DownloadNamesAt(artifact, label, time.Now())
	files := make([]gin.H, 0, len(artifact.Files))
	for i := first; i < end; i++ {
		file := artifact.Files[i]
		ttl := min(time.Duration(deadline-common.GetTimestamp())*time.Second, customerExportDownloadTTL)
		if ttl <= 0 {
			c.AbortWithStatus(http.StatusGone)
			return
		}
		url, expiresAt, err := service.PresignCustomerExportURL(file.ObjectKey, ttl, artifact.StoreIdentity, filenames[i])
		if err != nil {
			common.ApiErrorMsg(c, "unable to issue download address")
			return
		}
		if expiresAt > deadline {
			c.AbortWithStatus(http.StatusGone)
			return
		}
		files = append(files, gin.H{
			"file_name": filenames[i], "url": url, "expires_at": expiresAt,
			"size_bytes": file.SizeBytes, "line_count": file.LineCount, "sha256": file.Sha256,
		})
	}
	c.Header("Cache-Control", "no-store")
	common.ApiSuccess(c, gin.H{"files": files, "empty_result": false, "generated_at": artifactGeneratedAt(artifact)})
}

func artifactGeneratedAt(artifact *model.CustomerExportArtifact) int64 {
	if artifact == nil {
		return 0
	}
	return artifact.GeneratedAt
}

var customerExportDownloadTTL = 5 * time.Minute

func respondCustomerExportError(c *gin.Context, err error) {
	var message *common.Message
	switch {
	case errors.Is(err, model.ErrBillingStatementMaintenanceActive):
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, err)
	case errors.Is(err, model.ErrCustomerExportUserBusy):
		c.JSON(http.StatusConflict, gin.H{
			"success": false,
			"code":    "export_user_busy",
			"message": "You already have an active export job. Wait for it to finish or cancel it.",
		})
	case errors.Is(err, model.ErrCustomerExportQueueBusy):
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "Export service is busy. Please try again later."})
	case errors.Is(err, model.ErrCustomerExportNotFound):
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "export job not found"})
	case errors.Is(err, model.ErrCustomerExportNotCancellable):
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": "export job cannot be cancelled"})
	case errors.Is(err, model.ErrCustomerExportBackendUnsupported):
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Export is not available for this log database backend."})
	case errors.Is(err, service.ErrCustomerExportStorageUnavailable):
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "Export requires object storage to be configured."})
	case errors.Is(err, service.ErrConsumptionDisplayUnavailable):
		c.AbortWithStatus(http.StatusServiceUnavailable)
	case errors.Is(err, service.ErrCustomerExportInvalidRequest):
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
	case errors.As(err, &message):
		common.ApiErrorStatus(c, http.StatusConflict, message)
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "unable to process customer export"})
	}
}
