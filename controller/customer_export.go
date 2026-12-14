package controller

import (
	"context"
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
	ConfirmExisting    bool   `json:"confirm_existing,omitempty"`
	ForceNew           bool   `json:"force_new,omitempty"`
	StatementVersion   string `json:"statement_version,omitempty"`
	ReportVersion      string `json:"report_version,omitempty"`
	BillingDate        string `json:"billing_date,omitempty"`
	ExpectedIncomplete *bool  `json:"expected_incomplete,omitempty"`
	SourceJobID        string `json:"source_job_id,omitempty"`
	JobType            string `json:"job_type"`
	StartTimestamp     int64  `json:"start_timestamp"`
	EndTimestamp       int64  `json:"end_timestamp"`
	LogTypes           []int  `json:"log_types,omitempty"`
	TokenId            *int   `json:"token_id,omitempty"`
	ChannelId          *int   `json:"channel_id,omitempty"`
	TokenName          string `json:"token_name,omitempty"`
	Group              string `json:"group,omitempty"`
	RequestId          string `json:"request_id,omitempty"`
	UpstreamRequestId  string `json:"upstream_request_id,omitempty"`
	Username           string `json:"username,omitempty"`
	ModelName          string `json:"model_name,omitempty"`
	BillingMode        string `json:"billing_mode,omitempty"`
	Language           string `json:"language,omitempty"`
}

func parseCustomerExportRequest(c *gin.Context) (service.CustomerExportRequest, bool) {
	var request customerExportHttpRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		common.ApiErrorMsg(c, "invalid export request")
		return service.CustomerExportRequest{}, false
	}
	return service.CustomerExportRequest{
		ConfirmExisting:    request.ConfirmExisting,
		ForceNew:           request.ForceNew,
		ReportVersion:      request.ReportVersion,
		StatementVersion:   request.StatementVersion,
		BillingDate:        request.BillingDate,
		ExpectedIncomplete: request.ExpectedIncomplete,
		SourceJobID:        request.SourceJobID,
		JobType:            request.JobType,
		StartTimestamp:     request.StartTimestamp,
		EndTimestamp:       request.EndTimestamp,
		LogTypes:           request.LogTypes,
		TokenId:            request.TokenId,
		ChannelId:          request.ChannelId,
		TokenName:          request.TokenName,
		Group:              request.Group,
		RequestId:          request.RequestId,
		UpstreamRequestId:  request.UpstreamRequestId,
		Username:           request.Username,
		ModelName:          request.ModelName,
		BillingMode:        request.BillingMode,
		Language:           request.Language,
	}, true
}

func CreateSelfCustomerExport(c *gin.Context) {
	request, ok := parseCustomerExportRequest(c)
	if !ok {
		return
	}
	request.ChannelId = nil
	request.UpstreamRequestId = ""
	request.AllowPendingVersion = c.GetInt("role") >= common.RoleAdminUser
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
	if request.JobType == model.CustomerExportJobTypeCustomerStatements {
		if c.Query("user_id") != "" || c.Query("username") != "" {
			common.ApiErrorMsg(c, "invalid export request")
			return
		}
		job, err := service.SubmitCustomerStatementsExport(c.Request.Context(), c.GetInt("id"), request)
		if err != nil {
			respondCustomerExportError(c, err)
			return
		}
		c.JSON(http.StatusAccepted, gin.H{"success": true, "message": "", "data": job.ToView()})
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
	var identityErr error
	if request.JobType == model.CustomerExportJobTypeUsageLogs {
		_, identityErr = model.GetBillingReconciliationUser(c.Request.Context(), userId)
	} else if request.StatementVersion == "" || request.JobType != model.CustomerExportJobTypeStatementDetails {
		_, identityErr = model.GetDailyReportCustomer(c.Request.Context(), userId)
	}
	if err := identityErr; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "user not found"})
			return
		}
		respondCustomerExportError(c, err)
		return
	}
	request.AllowPendingVersion = true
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
	jobs, total, err := model.ListCustomerExportJobs(c.Request.Context(), c.GetInt("id"), page, pageSize)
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
	view.PreparedArchive = service.CanPrepareStatementArchive(job)
	if c.GetInt("role") < common.RoleAdminUser {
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
	if c.Query("verify_existing") == "true" {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		available, err := service.CheckExistingAzureStatementExport(ctx, job)
		cancel()
		if err != nil {
			respondCustomerExportError(c, err)
			return
		}
		if !available {
			c.JSON(http.StatusGone, gin.H{"success": false, "message": "export file is no longer available"})
			return
		}
	}
	respondCustomerExportDownload(c, job)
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
	return job, true
}

func respondCustomerExportDownload(c *gin.Context, job *model.CustomerExportJob) {
	if job.Status != model.CustomerExportJobStatusSucceeded || job.ExpiresAt <= 0 || job.ExpiresAt <= common.GetTimestamp() {
		common.ApiErrorMsg(c, "export file is no longer available")
		return
	}
	artifact := job.DecodeArtifact()
	if job.JobType == model.CustomerExportJobTypeStatementArchive && (artifact == nil || len(artifact.Files) != 1) {
		c.Status(http.StatusGone)
		return
	}
	if artifact == nil || len(artifact.Files) == 0 {
		common.ApiSuccess(c, gin.H{"files": []any{}, "empty_result": true, "generated_at": artifactGeneratedAt(artifact)})
		return
	}
	ttl := time.Duration(min(artifact.ExpiresAt, job.ExpiresAt)-common.GetTimestamp()) * time.Second
	if ttl <= 0 {
		c.Status(http.StatusGone)
		return
	}
	if ttl > customerExportDownloadTTL {
		ttl = customerExportDownloadTTL
	}
	label := model.CustomerDownloadLabel(c.Request.Context(), job.TargetUserId)
	_, filenames := job.DownloadNames(artifact, label)
	files := make([]gin.H, 0, len(artifact.Files))
	for i, file := range artifact.Files {
		var url string
		var expiresAt int64
		var err error
		if job.JobType == model.CustomerExportJobTypeStatementArchive {
			url, expiresAt, err = service.PresignStatementArchive(c.Request.Context(), job, ttl)
			if errors.Is(err, service.ErrCustomerExportArchiveUnavailable) {
				c.Status(http.StatusGone)
				return
			}
		} else {
			url, expiresAt, err = service.PresignCustomerExportURL(file.ObjectKey, ttl, artifact.StoreIdentity, filenames[i])
		}
		if err != nil {
			common.ApiErrorMsg(c, "unable to issue download address")
			return
		}
		files = append(files, gin.H{
			"file_name": filenames[i], "url": url, "expires_at": expiresAt,
			"size_bytes": file.SizeBytes, "line_count": file.LineCount, "sha256": file.Sha256,
		})
	}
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
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": "You already have an active export job. Wait for it to finish or cancel it."})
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
	case errors.Is(err, service.ErrCustomerExportInvalidRequest):
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
	case errors.As(err, &message):
		common.ApiErrorStatus(c, http.StatusConflict, message)
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "unable to process customer export"})
	}
}
