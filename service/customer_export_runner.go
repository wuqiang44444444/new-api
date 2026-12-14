package service

import (
	"bufio"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
)

// 客户导出调度器：注册为独立 SystemTask 类型，复用现有租约设施保证全站
// 同一时刻只有一个源数据读取执行器。ExportJob 行是申请与交付的操作事实；
// SystemTask 只负责唤醒、租约与调度，不为每个客户发明 task type。

const (
	// SystemTask 唤醒任务类型；见 model.SystemTaskTypeCustomerExport。
	SystemTaskTypeCustomerExport = model.SystemTaskTypeCustomerExport

	// 计划 7.4 建议起点（待验证参数，不是 SLA）。
	customerExportBatchSize          = 1000
	customerExportBatchTimeout       = 5 * time.Second
	customerExportMaxRatePerSecond   = 2000
	customerExportJobBudget          = 10 * time.Minute
	customerExportQueueWaitBudget    = 30 * time.Minute
	customerExportRunSlice           = 8 * time.Minute
	customerExportFileRetention      = 24 * time.Hour
	customerExportRecordRetention    = 7 * 24 * time.Hour
	customerExportDownloadURLTTL     = 5 * time.Minute
	customerExportProgressInterval   = 2 * time.Second
	customerExportTotalBytes         = 512 << 20
	customerExportCleanupLimitPerRun = 5
	customerExportCleanupFilesPerJob = 10
)

var ErrCustomerExportInvalidRequest = errors.New("invalid export request")

type customerExportHandler struct{}

func (customerExportHandler) Type() string { return model.SystemTaskTypeCustomerExport }

func (customerExportHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	resume := runCustomerExportScheduler(ctx, runnerID+"-"+task.TaskID)
	status := model.SystemTaskStatusSucceeded
	if ctx.Err() != nil {
		status = model.SystemTaskStatusFailed
	}
	if err := model.FinishSystemTask(task.TaskID, runnerID, status, nil, ""); err != nil {
		logger.LogWarn(ctx, "customer export scheduler could not finish its task")
		return
	}
	if resume && ctx.Err() == nil {
		if queued, err := model.CountQueuedCustomerExportJobs(); err == nil && queued > 0 {
			_, _, _ = EnqueueSystemTask(SystemTaskTypeCustomerExport, nil)
		}
	}
}

// Periodic discovery repairs missed notifications and retries object cleanup.
func (customerExportHandler) Enabled() bool           { return true }
func (customerExportHandler) Interval() time.Duration { return time.Minute }
func (customerExportHandler) NewPayload() any         { return nil }

func init() {
	RegisterSystemTaskHandler(customerExportHandler{})
}

// SubmitCustomerExportJob 校验并规范化提交范围，原子受理后唤醒调度器。
// 鉴权、目标客户与角色由调用方（controller）先行校验。
func SubmitCustomerExportJob(initiatorId int, targetUserId int, request CustomerExportRequest) (*model.CustomerExportJob, error) {
	if model.StatementExportPaused(request.JobType) {
		return nil, model.ErrBillingStatementMaintenanceActive
	}
	if request.JobType == model.CustomerExportJobTypeCustomerStatements || request.BillingDate != "" || request.ExpectedIncomplete != nil || request.SourceJobID != "" {
		return nil, ErrCustomerExportInvalidRequest
	}
	if len(request.ReportVersion) > billingExportVersionMaxBytes {
		return nil, fmt.Errorf("%w: invalid billing report version", ErrCustomerExportInvalidRequest)
	}
	if err := model.AuthorizeCustomerExport(context.Background(), initiatorId, targetUserId); err != nil {
		return nil, err
	}
	store, err := currentExportObjectStore()
	if err != nil {
		return nil, err
	}
	if request.StatementVersion == "" && common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return nil, model.ErrCustomerExportBackendUnsupported
	}
	filters, err := normalizeCustomerExportFilters(request.JobType, request)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrCustomerExportInvalidRequest, err)
	}
	details := request.JobType == model.CustomerExportJobTypeStatementDetails
	if (request.ConfirmExisting || request.ForceNew) && (!details || (request.ConfirmExisting && request.ForceNew)) {
		return nil, ErrCustomerExportInvalidRequest
	}
	if details && filters.EndTimestamp-filters.StartTimestamp == int64(24*time.Hour/time.Second) {
		filters.StatementPartLimits = &model.StatementExportPartLimits{Rows: statementDailyPartRows, Bytes: statementDailyPartBytes}
	}
	revisionCtx, cancel := context.WithTimeout(context.Background(), customerExportBatchTimeout)
	defer cancel()
	if request.StatementVersion != "" {
		if request.JobType != model.CustomerExportJobTypeStatementDetails || request.ReportVersion != "" ||
			len(request.StatementVersion) > 64 || filters.ChannelId != nil || filters.Group != "" || filters.Username != "" || filters.UpstreamRequestId != "" {
			return nil, ErrCustomerExportInvalidRequest
		}
		filters.StatementDraftId = request.StatementVersion
		version, err := authorizedStatementVersionExport(revisionCtx, initiatorId, targetUserId, filters, request.AllowPendingVersion)
		if err != nil {
			return nil, err
		}
		filters.Currency, filters.CurrencyRate, filters.QuotaPerUnit = version.Currency, version.CurrencyRate, version.QuotaPerUnit
	} else if request.JobType == model.CustomerExportJobTypeStatementSummary || request.JobType == model.CustomerExportJobTypeStatementDetails {
		version := request.ReportVersion
		monthStart, monthEnd := customerExportMonth(filters.StartTimestamp)
		if version != "" && (filters.StartTimestamp != monthStart || filters.EndTimestamp != monthEnd) {
			_, report, err := model.ResolveBillingReport(revisionCtx, monthStart, monthEnd-1, version)
			switch {
			case err == nil:
				version = report.VersionForDays(filters.StartTimestamp, filters.EndTimestamp)
			case !errors.Is(err, model.ErrBillingReportChanged):
				return nil, err
			}
			// A caller may also bind the selected dates directly. The freeze
			// below requires that exact current range before accepting the job.
		}
		if _, err := freezeBillingExportReport(revisionCtx, &filters, version); err != nil {
			return nil, err
		}
	}
	sourceVersion, err := model.CustomerStatementExportSourceVersion(revisionCtx, targetUserId, request.JobType, filters)
	if err != nil {
		return nil, err
	}
	reuse := model.CustomerExportReuse{SourceVersion: sourceVersion, StoreIdentity: store.ExportIdentity()}
	azure, usingAzure := store.(*azureBlobArtifactStore)
	checkAzureExisting := usingAzure && details && !request.ForceNew
	if checkAzureExisting {
		existing, err := findAvailableAzureStatementExport(revisionCtx, azure, initiatorId, targetUserId, filters, reuse)
		if existing != nil {
			existing.ConfirmExisting = request.ConfirmExisting
		}
		if err != nil || existing != nil {
			return existing, err
		}
	}
	if request.ForceNew {
		reuse = model.CustomerExportReuse{}
	}
	job, created, err := model.CreateCustomerExportJob(initiatorId, targetUserId, request.JobType, filters, reuse)
	if err != nil {
		return nil, err
	}
	// A matching active job can finish between the availability check and
	// creation. Validate all completed Azure files before returning the job.
	if checkAzureExisting && !created && job.Status == model.CustomerExportJobStatusSucceeded {
		available, err := offerAzureStatementExport(revisionCtx, azure, job)
		job.ConfirmExisting = request.ConfirmExisting && available
		if err != nil || available {
			return job, err
		}
		job, created, err = model.CreateCustomerExportJob(initiatorId, targetUserId, request.JobType, filters)
		if err != nil {
			return nil, err
		}
	}
	if created {
		if _, _, err := EnqueueSystemTask(SystemTaskTypeCustomerExport, nil); err != nil {
			logger.LogWarn(context.Background(), fmt.Sprintf("customer export scheduler wake failed: %v", err))
		}
	}
	return job, nil
}

// CustomerExportRequest 是控制台提交的原始范围；规范化后冻结进任务行。
type CustomerExportRequest struct {
	ConfirmExisting        bool
	ForceNew               bool
	ReportVersion          string
	StatementVersion       string
	AllowPendingVersion    bool
	BillingDate            string
	ExpectedIncomplete     *bool
	SourceJobID            string
	UpstreamEvidenceFilter string
	UpstreamAllChannels    bool
	ProviderModelFallback  *bool
	JobType                string
	StartTimestamp         int64
	EndTimestamp           int64
	LogTypes               []int
	TokenId                *int
	ChannelId              *int   `json:"channel_id,omitempty"`
	TokenName              string `json:"token_name,omitempty"`
	Group                  string `json:"group,omitempty"`
	RequestId              string `json:"request_id,omitempty"`
	UpstreamRequestId      string `json:"upstream_request_id,omitempty"`
	Username               string `json:"username,omitempty"`
	ModelName              string
	BillingMode            string
	Language               string
}

// normalizeCustomerExportFilters 冻结提交时的规范化范围。使用记录导出可跨月
// 但不超过 31 天；账单类固定自然月，管理员全客户导出也支持显式自然日。
// 账期按 Asia/Shanghai 左闭右开。
// The estimate follows the console locale. New files use the billing export language.
const billingExportLanguage = "zh"

var customerExportLanguages = map[string]bool{
	"en": true, "zh": true, "zh-TW": true, "fr": true, "ru": true, "ja": true, "vi": true,
}

func normalizeCustomerExportLanguage(language string) string {
	trimmed := strings.ToLower(strings.TrimSpace(language))
	switch trimmed {
	case "zhcn":
		return "zh"
	case "zhtw":
		return "zh-TW"
	}
	if customerExportLanguages[trimmed] {
		return trimmed
	}
	// Accept common BCP-47 forms such as zh-CN / zh_TW / en-US by their
	// primary subtag when the region variant is not separately supported.
	if idx := strings.IndexAny(trimmed, "-_"); idx > 0 {
		base := trimmed[:idx]
		if base == "zh" {
			// zh-CN/zh-SG map to zh; zh-HK/zh-MO/zh-TW map to zh-TW.
			region := strings.ToLower(trimmed[idx+1:])
			if region == "tw" || region == "hk" || region == "mo" || region == "hant" {
				return "zh-TW"
			}
			return "zh"
		}
		if customerExportLanguages[base] {
			return base
		}
	}
	return "en"
}

func normalizeCustomerExportFilters(jobType string, request CustomerExportRequest) (model.CustomerExportFilters, error) {
	filters := model.CustomerExportFilters{
		FieldVersion: customerExportFormatVersion(jobType),
		QuotaPerUnit: common.QuotaPerUnit, Currency: operation_setting.GetQuotaDisplayType(),
		CurrencyRate:      operation_setting.GetUsdToCurrencyRate(operation_setting.USDExchangeRate),
		StartTimestamp:    request.StartTimestamp,
		EndTimestamp:      request.EndTimestamp,
		TokenId:           request.TokenId,
		ChannelId:         request.ChannelId,
		TokenName:         request.TokenName,
		Group:             request.Group,
		RequestId:         request.RequestId,
		UpstreamRequestId: request.UpstreamRequestId,
		Username:          request.Username,
		ModelName:         strings.TrimSpace(request.ModelName),
		BillingMode:       strings.TrimSpace(request.BillingMode),
		Timezone:          "Asia/Shanghai",
		Language:          billingExportLanguage,
	}
	if filters.QuotaPerUnit <= 0 || math.IsNaN(filters.QuotaPerUnit) || math.IsInf(filters.QuotaPerUnit, 0) || filters.CurrencyRate <= 0 || math.IsNaN(filters.CurrencyRate) || math.IsInf(filters.CurrencyRate, 0) {
		return filters, errors.New("invalid export currency settings")
	}
	if jobType == model.CustomerExportJobTypeStatementSummary {
		filters.TokenId = nil
		filters.ChannelId = nil
		filters.TokenName, filters.Group, filters.RequestId, filters.UpstreamRequestId, filters.Username = "", "", "", "", ""
		filters.ModelName = ""
		filters.BillingMode = ""
	}
	if (filters.TokenId != nil && *filters.TokenId < 0) || (filters.ChannelId != nil && *filters.ChannelId < 0) {
		return filters, errors.New("invalid export identity filter")
	}
	for _, value := range []string{filters.TokenName, filters.Group, filters.RequestId, filters.UpstreamRequestId, filters.Username} {
		if len(value) > 255 {
			return filters, errors.New("invalid export text filter")
		}
	}
	if jobType == model.CustomerExportJobTypeCustomerStatements && request.BillingDate != "" {
		day, err := time.ParseInLocation(time.DateOnly, request.BillingDate, billingExportTimezone())
		if err != nil || day.Format(time.DateOnly) != request.BillingDate || filters.StartTimestamp != 0 || filters.EndTimestamp != 0 {
			return filters, errors.New("invalid billing date")
		}
		filters.BillingDate = request.BillingDate
		filters.StartTimestamp, filters.EndTimestamp = day.Unix(), day.AddDate(0, 0, 1).Unix()
	}
	if filters.StartTimestamp <= 0 || filters.EndTimestamp <= filters.StartTimestamp {
		return filters, errors.New("invalid export time range")
	}
	if jobType != model.CustomerExportJobTypeStatementSummary {
		if len(request.LogTypes) > 7 {
			return filters, errors.New("too many log type filters")
		}
		if len(request.LogTypes) > 0 {
			for _, logType := range request.LogTypes {
				switch logType {
				case model.LogTypeConsume, model.LogTypeRefund, model.LogTypeError, model.LogTypeTopup, model.LogTypeSystem, model.LogTypeManage, model.LogTypeLogin:
				default:
					return filters, errors.New("invalid log type filter")
				}
			}
			seen := make(map[int]bool, len(request.LogTypes))
			for _, logType := range request.LogTypes {
				if !seen[logType] {
					filters.LogTypes = append(filters.LogTypes, logType)
					seen[logType] = true
				}
			}
		}
	}
	switch jobType {
	case model.CustomerExportJobTypeUsageLogs:
		if filters.EndTimestamp-filters.StartTimestamp > int64(31*24*time.Hour/time.Second) {
			return filters, errors.New("usage log export range cannot exceed 31 days")
		}
	case model.CustomerExportJobTypeStatementSummary, model.CustomerExportJobTypeStatementDetails, model.CustomerExportJobTypeCustomerStatements:
		if filters.BillingDate != "" {
			break
		}
		monthStart, monthEnd := customerExportMonth(filters.StartTimestamp)
		if jobType == model.CustomerExportJobTypeStatementDetails &&
			(request.JobType == "" || request.JobType == model.CustomerExportJobTypeStatementDetails) {
			if filters.EndTimestamp > monthEnd ||
				time.Unix(filters.StartTimestamp, 0).In(billingExportTimezone()).Format("15:04:05") != "00:00:00" ||
				time.Unix(filters.EndTimestamp, 0).In(billingExportTimezone()).Format("15:04:05") != "00:00:00" {
				return filters, errors.New("statement details require whole days within one Shanghai calendar month")
			}
		} else if filters.StartTimestamp != monthStart || filters.EndTimestamp != monthEnd {
			return filters, errors.New("billing export must cover one natural month in Asia/Shanghai")
		}

	default:
		return filters, errors.New("invalid export job type")
	}
	if filters.BillingMode != "" && !model.ValidBillingReconciliationMode(filters.BillingMode) {
		return filters, errors.New("invalid billing mode filter")
	}
	if filters.ModelName != "" && len(filters.ModelName) > 255 {
		return filters, errors.New("invalid model_name filter")
	}
	return filters, nil
}

func customerExportMonth(timestamp int64) (int64, int64) {
	zone := billingExportTimezone()
	date := time.Unix(timestamp, 0).In(zone)
	start := time.Date(date.Year(), date.Month(), 1, 0, 0, 0, 0, zone)
	return start.Unix(), start.AddDate(0, 1, 0).Unix()
}

// runCustomerExportScheduler 是 SystemTask 处理器主循环：先做小预算恢复与
// 清理，然后按预算逐个认领并执行排队任务；预算结束后若仍有排队任务则重新
// 唤醒自己，不允许永不退出的循环占据调度设施。
func runCustomerExportScheduler(ctx context.Context, runnerID string) bool {
	if _, err := model.RecoverInterruptedCustomerExportJobs(common.GetTimestamp()); err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("customer export recovery failed: %v", err))
	}
	maintenanceCtx, stopMaintenance := context.WithTimeout(ctx, 30*time.Second)
	cleanupCustomerExportTemporaryFiles(maintenanceCtx)
	customerExportCleanupPass(maintenanceCtx)
	stopMaintenance()
	deadline := time.Now().Add(customerExportRunSlice)
	policy := customerStatementExportPolicy{beforeBatch: func(context.Context) error { return errCustomerStatementExportPressure }}
	sourceCtx, closeSource, sourceErr := model.OpenUsageReportSource(ctx)
	if sourceErr == nil {
		defer closeSource()
		ctx = sourceCtx
		policy = newCustomerStatementExportPolicy()
	}
	pressure := customerExportPressureTracker{statementPolicy: policy}
	var archiveDone chan struct{}
	defer func() {
		if archiveDone != nil {
			<-archiveDone
		}
	}()
	for ctx.Err() == nil && (archiveDone != nil || time.Now().Before(deadline)) {
		select {
		case <-archiveDone:
			archiveDone = nil
			continue
		default:
		}
		pressure.step(model.CustomerExportLogDatabasePressure())
		if pressure.degraded && archiveDone == nil {
			// 压力窗口内不领取新任务；排队任务由末尾重新唤醒在冷却后再处理。
			logger.LogWarn(ctx, "customer export scheduler paused by database pressure")
			return false
		}
		executor := "customer-export-" + runnerID + "-" + common.GetRandomString(8)
		var job *model.CustomerExportJob
		if !pressure.degraded {
			claim := model.ClaimNextQueuedCustomerExportJob
			if archiveDone != nil {
				claim = model.ClaimQueuedDataExport
			}
			var err error
			job, err = claim(executor, customerExportLeaseUntil(), int64(customerExportQueueWaitBudget.Seconds()))
			if err != nil {
				logger.LogWarn(ctx, fmt.Sprintf("customer export claim failed: %v", err))
				break
			}
		}
		// Keep sampling while the ZIP owns the scheduler lease. A brief
		// spike must not stall the source queue for the rest of the ZIP.
		if job == nil && archiveDone != nil {
			select {
			case <-archiveDone:
				archiveDone = nil
			case <-ctx.Done():
				return false
			case <-time.After(customerExportPressurePause):
			}
			continue
		}
		if job == nil {
			break
		}
		if job.JobType == model.CustomerExportJobTypeStatementArchive {
			archiveDone = make(chan struct{})
			go func(done chan struct{}) {
				defer close(done)
				runCustomerExportJob(ctx, job, executor, nil)
			}(archiveDone)
			continue
		}
		if runCustomerExportJob(ctx, job, executor, &pressure) {
			if pressure.statementPolicy.beforeBatch(ctx) == nil {
				return false // retry source and storage outages on periodic discovery
			}
			for time.Now().Before(deadline) {
				if waitDailyReportBudget(ctx, reportObservationInterval) != nil {
					return false
				}
				if pressure.statementPolicy.beforeBatch(ctx) == nil {
					break
				}
			}
		}
	}
	return ctx.Err() == nil
}

func customerExportLeaseUntil() int64 {
	return common.GetTimestamp() + int64(systemTaskLockTTL.Seconds())*2
}

// customerExportCleanupPass 是每次调度运行的小预算维护：应用层到期失效、
// 有界数量的物理删除与任务记录保留期清理。
func customerExportCleanupPass(ctx context.Context) {
	ctx, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	now := common.GetTimestamp()
	_, err := model.ExpireCustomerExportArtifacts(now)
	if err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("customer export expire pass failed: %v", err))
		return
	}
	store, storeErr := currentExportObjectStore()
	if storeErr != nil {
		return
	}
	pending, err := model.FindExpiredCustomerExportArtifacts(customerExportCleanupLimitPerRun)
	if err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("customer export cleanup list failed: %v", err))
		return
	}
	for _, job := range pending {
		if ctx.Err() != nil {
			return
		}
		if err := model.RecordCustomerExportCleanupAttempt(ctx, job.JobID, now); err != nil {
			return
		}
		artifact := job.DecodeArtifact()
		if artifact == nil {
			logger.LogWarn(ctx, "customer export artifact metadata is unreadable; retaining reference")
			continue
		}
		if artifact.StoreIdentity == "" || artifact.StoreIdentity != store.ExportIdentity() {
			continue
		}
		for _, key := range artifact.ObsoleteKeys {
			artifact.Files = append(artifact.Files, model.CustomerExportArtifactFile{ObjectKey: key})
		}
		artifact.ObsoleteKeys = nil
		var attempted int
		var failed []model.CustomerExportArtifactFile
		for _, file := range artifact.Files[:min(len(artifact.Files), customerExportCleanupFilesPerJob)] {
			if ctx.Err() != nil {
				break
			}
			deleteCtx, cancel := context.WithTimeout(ctx, customerExportBatchTimeout)
			if err := store.ExportDeleteObject(deleteCtx, file.ObjectKey); err != nil {
				failed = append(failed, file)
			}
			cancel()
			attempted++
		}
		if attempted > 0 || len(artifact.Files) == 0 {
			artifact.Files = append(artifact.Files[attempted:], failed...)
			persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), customerExportBatchTimeout)
			err := model.SaveCustomerExportCleanupRemainder(persistCtx, job.JobID, artifact)
			cancel()
			if err != nil {
				logger.LogWarn(ctx, "customer export cleanup checkpoint could not be saved")
			}
		}
	}
	if _, err := model.CleanupCustomerExportJobRecords(now, int64(customerExportRecordRetention.Seconds())); err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("customer export record cleanup failed: %v", err))
	}
}

// runCustomerExportJob 执行单个任务：执行前再次校验存储能力；失败路径删除
// 未发布产物并进入明确终态，不发布部分文件。
func runCustomerExportJob(ctx context.Context, job *model.CustomerExportJob, executor string, pressure *customerExportPressureTracker) bool {
	if model.StatementExportPaused(job.JobType) {
		return false
	}
	ctx = model.WithBillingStatementRefundReferenceCache(ctx)
	if err := model.CheckCustomerExportExecution(ctx, job.JobID, executor, common.GetTimestamp()); err != nil {
		status := model.CustomerExportJobStatusFailed
		if errors.Is(err, model.ErrCustomerExportCancelled) {
			status = model.CustomerExportJobStatusCancelled
		}
		_ = model.FinishCustomerExportJob(job.JobID, executor, status, "authorization_or_lease", "export no longer authorized or active", nil)
		logger.LogWarn(context.Background(), fmt.Sprintf("customer export stopped: job=%s type=%s code=authorization_or_lease", job.JobID, job.JobType))
		return false
	}
	ctx, stop := monitorCustomerExport(ctx, job, executor)
	filters, err := job.DecodeFilters()
	if err == nil {
		err = upgradeUnstagedBillingExport(ctx, job, &filters)
	}
	expectedFieldVersion := customerExportFormatVersion(job.JobType)
	if supportsLegacyBillingExportFormat(job.JobType, filters) {
		expectedFieldVersion = filters.FieldVersion
	}
	if err == nil && (filters.FieldVersion != expectedFieldVersion ||
		(isDailyBillingExport(job.JobType) && filters.BillingReportVersion == "" && filters.StatementDraftId == "")) {
		err = errCustomerExportFormatChanged
	}
	var sourceVersion string
	if err == nil {
		sourceVersion, err = model.CustomerStatementExportSourceVersion(ctx, job.TargetUserId, job.JobType, filters)
	}
	if err == nil && filters.BillingReportVersion != "" {
		ctx, _, err = model.ResolveAcceptedBillingExport(ctx, filters.StartTimestamp, filters.EndTimestamp-1, filters.BillingReportVersion, job.JobID)
	}
	var artifact *model.CustomerExportArtifact
	workDir := filepath.Join(customerExportTemporaryRoot(), job.JobID)
	if job.JobType != model.CustomerExportJobTypeStatementDetails {
		defer os.RemoveAll(workDir)
	}
	if err == nil {
		switch job.JobType {
		case model.CustomerExportJobTypeStatementArchive:
			artifact, err = executeCustomerExportShareArchive(ctx, job, filters)
		case model.CustomerExportJobTypeCustomerStatements:
			artifact, err = executeCustomerStatementsExport(ctx, job, filters, workDir)
		case model.CustomerExportJobTypeUpstreamSummary:
			artifact, err = executeUpstreamSummaryExport(ctx, job, filters, workDir, pressure)
		case model.CustomerExportJobTypeUpstreamDetails:
			artifact, err = executeUpstreamExport(ctx, job, filters, workDir, pressure)
		case model.CustomerExportJobTypeUsageSummary:
			artifact, err = executeUsageAnalyticsExport(ctx, job, filters, workDir)
		case model.CustomerExportJobTypeStatementVersion:
			err = runBillingStatementVersionGeneration(ctx, job, pressure)
		case model.CustomerExportJobTypeStatementSummary, model.CustomerExportJobTypeStatementDetails:
			if filters.BillingReportVersion == "-" {
				artifact = &model.CustomerExportArtifact{
					Files: []model.CustomerExportArtifactFile{}, GeneratedAt: common.GetTimestamp(),
					MissingDates: model.CustomerStatementExportMissingDates(ctx, filters),
				}
				break
			}
			if job.JobType == model.CustomerExportJobTypeStatementSummary {
				artifact, err = executeCustomerExportSummary(ctx, job, filters, workDir)
				break
			}
			policy := newCustomerStatementExportPolicy()
			if pressure != nil && pressure.statementPolicy.beforeBatch != nil {
				policy = pressure.statementPolicy
			}
			artifact, err = executeCustomerStatementExport(ctx, job, filters, workDir, policy)
		case model.CustomerExportJobTypeUsageLogs:
			artifact, err = executeCustomerExportLogScan(ctx, job, filters, workDir, executor, pressure)
		default:
			err = errors.New("unknown export job type")
		}
	}
	if err == nil && artifact != nil && sourceVersion != "" {
		currentVersion, revisionErr := model.CustomerStatementExportSourceVersion(ctx, job.TargetUserId, job.JobType, filters)
		if revisionErr == nil && currentVersion == sourceVersion {
			artifact.SourceVersion = sourceVersion
			// Empty exports have no uploaded object but still have a delivery identity.
			if artifact.StoreIdentity == "" {
				if store, storeErr := currentExportObjectStore(); storeErr == nil {
					artifact.StoreIdentity = store.ExportIdentity()
				}
			}
		}
	}
	if cause := context.Cause(ctx); cause != nil {
		err = cause
	}
	if job.JobType == model.CustomerExportJobTypeStatementDetails && errors.Is(err, model.ErrCustomerExportStateConflict) {
		if cancelled, readErr := model.IsCustomerExportCancelRequested(job.JobID); readErr == nil && cancelled {
			err = model.ErrCustomerExportCancelled
		}
	}
	if err == nil {
		err = model.ValidateBillingStatementRefundReferenceCache(ctx)
	}
	if err == nil {
		err = model.CheckCustomerExportExecution(ctx, job.JobID, executor, common.GetTimestamp())
	}
	stop()
	if job.JobType == model.CustomerExportJobTypeStatementDetails &&
		(errors.Is(err, errCustomerStatementExportPressure) || errors.Is(err, errCustomerStatementExportYield) ||
			errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		pauseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), customerExportBatchTimeout)
		pauseErr := model.PauseCustomerStatementExport(pauseCtx, job.JobID, executor, common.GetTimestamp(), false,
			errors.Is(err, errCustomerStatementExportPressure))
		cancel()
		if pauseErr == nil {
			return !errors.Is(err, errCustomerStatementExportYield)
		}
		if cancelled, readErr := model.IsCustomerExportCancelRequested(job.JobID); readErr == nil && cancelled {
			_ = model.FinishCustomerExportJob(job.JobID, executor, model.CustomerExportJobStatusCancelled, "cancelled", "", nil)
		}
		return true
	}
	if job.JobType == model.CustomerExportJobTypeStatementArchive && err != nil {
		var networkError net.Error
		retryable := errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
			errors.Is(err, ErrCustomerExportStorageUnavailable) || errors.Is(err, io.ErrUnexpectedEOF) || errors.As(err, &networkError)
		if retryable && job.CanRetryArchive() {
			requeueCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), customerExportBatchTimeout)
			queued, requeueErr := model.RequeueStatementArchive(requeueCtx, job, common.GetTimestamp(), false)
			cancel()
			if queued || requeueErr != nil {
				return true
			}
		}
		if cancelled, readErr := model.IsCustomerExportCancelRequested(job.JobID); readErr == nil && cancelled {
			err = model.ErrCustomerExportCancelled
		} else if errors.Is(err, model.ErrCustomerExportStateConflict) {
			// Leave lease loss to recovery. A stale worker cannot fail its successor.
			return true
		}
	}
	status, code := model.CustomerExportJobStatusSucceeded, ""
	if err != nil {
		status, code = model.CustomerExportJobStatusFailed, "generation_failed"
		artifact = nil // Pending references stay durable for cleanup.
		if errors.Is(err, model.ErrCustomerExportCancelled) || errors.Is(err, errCustomerExportCancelled) {
			status, code = model.CustomerExportJobStatusCancelled, "cancelled"
		} else if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errCustomerExportBudgetExceeded) {
			code = "budget_exceeded"
		} else if errors.Is(err, errCustomerExportFormatChanged) {
			code = "format_changed"
		} else if errors.Is(err, ErrCustomerExportStorageUnavailable) {
			code = "storage_unavailable"
		} else if errors.Is(err, model.ErrCustomerExportNotFound) || errors.Is(err, model.ErrCustomerExportStateConflict) {
			code = "authorization_or_lease"
		}
		logger.LogWarn(context.Background(), fmt.Sprintf("customer export failed: job=%s type=%s code=%s", job.JobID, job.JobType, code))
	}
	if finishErr := model.FinishCustomerExportJob(job.JobID, executor, status, code, "", artifact); finishErr != nil {
		// A cancellation may race the final gate. Never publish after it.
		if cancelled, readErr := model.IsCustomerExportCancelRequested(job.JobID); readErr == nil && cancelled {
			_ = model.FinishCustomerExportJob(job.JobID, executor, model.CustomerExportJobStatusCancelled, "cancelled", "", nil)
		}
		if job.JobType == model.CustomerExportJobTypeStatementVersion {
			_ = model.FinishCustomerExportJob(job.JobID, executor, model.CustomerExportJobStatusFailed, "publication_rejected", "", nil)
		}
		logger.LogWarn(context.Background(), fmt.Sprintf("customer export finish rejected: job=%s", job.JobID))
	}
	return false
}

var (
	errCustomerExportFormatChanged  = errors.New("export format changed; submit a new export")
	errCustomerExportCancelled      = errors.New("customer export cancelled")
	errCustomerExportBudgetExceeded = errors.New("customer export budget exceeded")
	errCustomerExportInterrupted    = errors.New("customer export executor interrupted")
)

// executeCustomerExportLogScan 按冻结条件分批 keyset 扫描并写 CSV；批次间
// 检查取消与租约，节流时不持有数据库连接或事务（7.3.1/7.3.2）。
func executeCustomerExportLogScan(ctx context.Context, job *model.CustomerExportJob, filters model.CustomerExportFilters, workDir string, executor string, pressure *customerExportPressureTracker) (*model.CustomerExportArtifact, error) {
	ctx = model.WithBillingStatementRefundReferenceCache(ctx)
	if pressure == nil {
		pressure = &customerExportPressureTracker{}
	}
	writer, err := newCustomerExportCsvWriter(workDir, "export", customerExportCsvShardBytes)
	if err != nil {
		return nil, err
	}
	defer writer.Cleanup()
	scope := customerExportScopeColumns{
		Language:     "zh",
		fieldVersion: filters.FieldVersion,
		JobID:        job.JobID, ExportType: job.JobType,
		PeriodStart: filters.StartTimestamp, PeriodEnd: filters.EndTimestamp,
		QuotaPerUnit: filters.QuotaPerUnit, Currency: filters.Currency, CurrencyRate: filters.CurrencyRate,
		Timezone: filters.Timezone, CustomerId: job.TargetUserId, GeneratedAt: common.GetTimestamp(),
	}
	if username, err := model.GetUsernameById(job.TargetUserId, false); err == nil && strings.TrimSpace(username) != "" {
		scope.CustomerName = username
	} else {
		scope.CustomerName = fmt.Sprintf("user-%d", job.TargetUserId)
	}

	batchParams := model.CustomerExportBatchParams{
		ModelName:      filters.ModelName,
		UserId:         job.TargetUserId,
		StartTimestamp: filters.StartTimestamp,
		EndTimestamp:   filters.EndTimestamp,
		LogTypes:       filters.LogTypes,
		TokenId:        filters.TokenId,
		ChannelId:      filters.ChannelId, TokenName: filters.TokenName, Group: filters.Group,
		RequestId: filters.RequestId, UpstreamRequestId: filters.UpstreamRequestId, Username: filters.Username,
		Limit: customerExportBatchSize,
	}
	upperCtx, stopUpper := context.WithTimeout(ctx, customerExportBatchTimeout)
	upper, upperErr := model.CustomerExportLogUpperBound(upperCtx)
	stopUpper()
	if upperErr != nil {
		return nil, upperErr
	}
	if upper == 0 {
		return &model.CustomerExportArtifact{Files: []model.CustomerExportArtifactFile{}, GeneratedAt: scope.GeneratedAt}, nil
	}
	batchParams.UpperId = upper
	progress := model.CustomerExportProgress{}
	var lastProgressWrite time.Time
	deadline := time.Now().Add(customerExportJobBudget)
	cursor := int64(0)
	for {
		pressure.step(model.CustomerExportLogDatabasePressure())
		if err := pressure.publishWaiting(ctx, job.JobID, executor, &progress); err != nil {
			return nil, err
		}
		if pressure.degraded {
			// 批次间退让：不持有数据库连接地等待一个冷却窗口，预算与取消
			// 仍然生效（7.3：核心请求延迟越过预算时不启动下一批查询）。
			select {
			case <-time.After(customerExportPressurePause):
			case <-ctx.Done():
				return nil, errCustomerExportInterrupted
			}
			continue
		}
		stop, err := customerExportBatchGate(ctx, job.JobID, executor, &deadline, &progress, &lastProgressWrite)
		if err != nil {
			return nil, err
		}
		if stop {
			return nil, errCustomerExportCancelled
		}
		batchStart := time.Now()
		batchCtx, cancelBatch := context.WithTimeout(ctx, customerExportBatchTimeout)
		rows, scanErr := model.NextCustomerExportLogBatch(batchCtx, withCustomerExportCursor(batchParams, cursor))
		var exportRows []model.CustomerExportRow
		var buildErr error
		scanned := len(rows)
		if scanErr == nil && scanned > 0 {
			// Auxiliary Task reads share the batch deadline. Native model filtering has run in SQL.
			exportRows, buildErr = model.BuildCustomerExportRows(batchCtx, rows, "", filters.BillingMode, func(log *model.Log, row *model.CustomerExportRow) {
				attachCustomerExportBillingExplanation(log, row, filters.QuotaPerUnit)
			})
			cursor = int64(rows[scanned-1].Id)
		}
		cancelBatch()
		if scanErr != nil {
			if ctx.Err() != nil || errors.Is(scanErr, context.DeadlineExceeded) {
				return nil, fmt.Errorf("%w: batch query timed out", errCustomerExportBudgetExceeded)
			}
			return nil, scanErr
		}
		if buildErr != nil {
			if ctx.Err() != nil || errors.Is(buildErr, context.DeadlineExceeded) {
				return nil, fmt.Errorf("%w: batch classification timed out", errCustomerExportBudgetExceeded)
			}
			return nil, buildErr
		}
		if scanned == 0 {
			break
		}
		for _, exportRow := range exportRows {
			if err := writer.AppendRow(exportRow, scope); err != nil {
				return nil, err
			}
		}
		progress.Scanned += int64(scanned)
		progress.Matched += int64(len(exportRows))
		progress.Written = progress.Matched
		progress.Files = int64(writer.shardIndex) + 1
		if scanned < batchParams.Limit {
			break
		}
		if sleep := customerExportRateThrottle(scanned, time.Since(batchStart)); sleep > 0 {
			select {
			case <-time.After(sleep):
			case <-ctx.Done():
				return nil, errCustomerExportInterrupted
			}
		}
	}
	files, paths, lines, _, err := writer.Finish()
	if err != nil {
		if errors.Is(err, errCustomerExportNoFiles) {
			// 空结果不是失败：发布零文件清单，界面据此提示无可导出记录。
			return &model.CustomerExportArtifact{Files: []model.CustomerExportArtifactFile{}, GeneratedAt: common.GetTimestamp()}, nil
		}
		return nil, err
	}
	artifact, err := uploadCustomerExportArtifact(ctx, job.JobID, files, paths, lines)
	if err == nil {
		artifact.GeneratedAt = scope.GeneratedAt
	}
	return artifact, err
}

func withCustomerExportCursor(params model.CustomerExportBatchParams, cursor int64) model.CustomerExportBatchParams {
	params.CursorId = cursor
	return params
}

// customerExportBatchGate 在每个批次前检查中断、预算、取消与租约，并按节流
// 频率持久化进度。返回 stop=true 表示用户已取消（任务进入取消中状态）。
func customerExportBatchGate(ctx context.Context, jobID string, executor string, deadline *time.Time, progress *model.CustomerExportProgress, lastProgressWrite *time.Time) (bool, error) {
	if ctx.Err() != nil {
		return false, errCustomerExportInterrupted
	}
	if time.Now().After(*deadline) {
		return false, fmt.Errorf("%w: job budget exhausted", errCustomerExportBudgetExceeded)
	}
	if err := model.CheckCustomerExportExecution(ctx, jobID, executor, common.GetTimestamp()); err != nil {
		if errors.Is(err, model.ErrCustomerExportCancelled) {
			return true, nil
		}
		return false, err
	}
	if time.Since(*lastProgressWrite) >= customerExportProgressInterval {
		*lastProgressWrite = time.Now()
		if err := model.UpdateCustomerExportProgress(ctx, jobID, executor, *progress); err != nil && !errors.Is(err, model.ErrCustomerExportStateConflict) {
			logger.LogWarn(ctx, fmt.Sprintf("customer export progress write failed: job=%s err=%v", jobID, err))
		}
	}
	return false, nil
}

const (
	// 7.3 数据库压力退让的保守固定阈值：目标部署给出基线前不提速，也不把
	// 退让当成永久暂停；监控不可用时的保守行为按计划执行。
	customerExportPressureWaitSeconds    = 0.25
	customerExportPressureRecoverWindows = 3
	customerExportPressurePause          = 5 * time.Second
)

// customerExportPressureTracker converts log-database pool wait samples into
// a degraded/healthy decision. Degraded means: stop claiming new jobs and
// pause between batches without holding a database connection.
type customerExportPressureTracker struct {
	initialized     bool
	lastWaitCount   int64
	lastWaitSeconds float64
	degraded        bool
	healthyWindows  int
	statementPolicy customerStatementExportPolicy
}

func (t *customerExportPressureTracker) step(sampleWaitCount int64, sampleWaitSeconds float64) {
	if !t.initialized {
		t.initialized = true
		t.lastWaitCount = sampleWaitCount
		t.lastWaitSeconds = sampleWaitSeconds
		return
	}
	// DBStats 的 WaitCount/WaitDuration 都是进程累计值：均值必须用窗口增量。
	newWaits := sampleWaitCount - t.lastWaitCount
	if newWaits < 0 {
		newWaits = 0
	}
	newWaitSeconds := sampleWaitSeconds - t.lastWaitSeconds
	if newWaitSeconds < 0 {
		newWaitSeconds = 0
	}
	t.lastWaitCount = sampleWaitCount
	t.lastWaitSeconds = sampleWaitSeconds
	avgWait := 0.0
	if newWaits > 0 {
		avgWait = newWaitSeconds / float64(newWaits)
	}
	if newWaits > 0 && avgWait > customerExportPressureWaitSeconds {
		t.degraded = true
		t.healthyWindows = 0
		return
	}
	if t.degraded {
		t.healthyWindows++
		if t.healthyWindows >= customerExportPressureRecoverWindows {
			t.degraded = false
			t.healthyWindows = 0
		}
	}
}

// customerExportRateThrottle 把读取速率约束在预算内；批次耗时已超过配额时
// 不额外睡眠。
func customerExportRateThrottle(rows int, elapsed time.Duration) time.Duration {
	if rows <= 0 || customerExportMaxRatePerSecond <= 0 {
		return 0
	}
	minDuration := time.Duration(float64(rows) / float64(customerExportMaxRatePerSecond) * float64(time.Second))
	if elapsed >= minDuration {
		return 0
	}
	return minDuration - elapsed
}

// executeCustomerExportSummary 从既有账单聚合输出 API Key × 模型叶子行。
// 空月份发布零文件清单，不伪造零金额账单。
func executeCustomerExportSummary(ctx context.Context, job *model.CustomerExportJob, filters model.CustomerExportFilters, workDir string) (*model.CustomerExportArtifact, error) {
	summaryCtx, cancelSummary := context.WithTimeout(ctx, customerExportJobBudget)
	defer cancelSummary()
	// Cancellation stays responsive even though the aggregation is one
	// request-scoped query: the read is bounded by the same 10-minute job
	// budget as the scan path and fails honestly when it cannot finish.
	statement, err := model.GetBillingCustomerStatement(
		summaryCtx, job.TargetUserId, filters.StartTimestamp, filters.EndTimestamp-1, "api_key",
		0, "", "",
		model.BillingStatementReadPolicy{
			BatchTimeout: customerExportBatchTimeout, MaxGroups: 10000,
			BeforeBatch: customerExportSummaryGate(&customerExportPressureTracker{}, job, nil),
		},
	)
	if err != nil {
		if summaryCtx.Err() != nil {
			return nil, fmt.Errorf("%w: month aggregation timed out", errCustomerExportBudgetExceeded)
		}
		return nil, err
	}
	username, err := model.GetUsernameById(job.TargetUserId, false)
	if err != nil || strings.TrimSpace(username) == "" {
		username = fmt.Sprintf("user-%d", job.TargetUserId)
	}
	scope := customerExportScopeColumns{
		ReportCoverage: filters.BillingReportCoverage,
		fieldVersion:   filters.FieldVersion,
		Language:       filters.Language,
		JobID:          job.JobID, ExportType: job.JobType,
		PeriodStart: filters.StartTimestamp, PeriodEnd: filters.EndTimestamp - 1,
		QuotaPerUnit: filters.QuotaPerUnit, Currency: filters.Currency, CurrencyRate: filters.CurrencyRate,
		Timezone: filters.Timezone, CustomerId: job.TargetUserId, GeneratedAt: common.GetTimestamp(), CustomerName: username,
	}
	files, paths, lines, err := writeCustomerExportSummaryCsv(workDir, scope, filters.Language, statement)
	if err != nil {
		return nil, err
	}
	missing := model.CustomerStatementExportMissingDates(ctx, filters)
	if lines == 0 {
		return &model.CustomerExportArtifact{Files: []model.CustomerExportArtifactFile{}, GeneratedAt: common.GetTimestamp(), MissingDates: missing}, nil
	}
	artifact, err := uploadCustomerExportArtifact(ctx, job.JobID, files, paths, lines)
	if err == nil {
		artifact.GeneratedAt = scope.GeneratedAt
		artifact.MissingDates = missing
	}
	return artifact, err
}

func writeCustomerExportSummaryCsv(workDir string, scope customerExportScopeColumns, language string, statement model.BillingCustomerStatement) ([]model.CustomerExportArtifactFile, []string, int64, error) {
	if len(statement.Groups) == 0 {
		return nil, nil, 0, nil
	}
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		return nil, nil, 0, err
	}
	file, err := os.CreateTemp(workDir, "summary-*")
	if err != nil {
		return nil, nil, 0, err
	}
	path := file.Name()
	defer func() { _ = file.Close() }()
	buffered := bufio.NewWriter(file)
	if _, err := buffered.WriteString(customerExportCsvBOM); err != nil {
		return nil, nil, 0, err
	}
	writer := csv.NewWriter(buffered)
	coverage := csvReportCoverage(language, scope.ReportCoverage)
	columns := billingUnitPriceColumns(customerSummaryColumns, scope.fieldVersion)
	if err := writer.Write(csvLabels(language, scope.Currency, columns)); err != nil {
		return nil, nil, 0, err
	}
	var lineCount int64
	for _, group := range statement.Groups {
		for _, summary := range group.Models {
			usage := summary.Usage
			original := exportCurrencyAmount(exportQuotaAmount(summary.OriginalQuota), scope)
			discount := ""
			if original != "" {
				discount = exportCurrencyAmount(exportQuotaAmount(summary.DiscountQuota), scope)
			}
			cacheCells, cacheNote := csvCacheWrites(language, usage.CacheWrites, usage.CacheWriteTokens)
			values := map[string]string{
				"api_key_name": exportCsvCellGuard(group.Name), "model": exportCsvCellGuard(summary.ModelName),
				"billing_mode":    customerStatementExportValue(language, "billing_mode", summary.BillingMode),
				"net_amount":      exportCurrencyAmount(strconv.FormatInt(usage.NetQuota, 10), scope),
				"gross_amount":    exportCurrencyAmount(strconv.FormatInt(usage.GrossQuota, 10), scope),
				"refund_amount":   exportCurrencyAmount(strconv.FormatInt(usage.RefundQuota, 10), scope),
				"original_amount": original, "discount_amount": discount,
				"requests": strconv.FormatInt(usage.Requests, 10), "billable_calls": strconv.FormatInt(usage.BillableCalls, 10),
				"refunded_calls": strconv.FormatInt(usage.RefundedCalls, 10), "input_tokens": strconv.FormatInt(usage.InputTokens, 10),
				"output_tokens": strconv.FormatInt(usage.OutputTokens, 10), "cache_read_tokens": strconv.FormatInt(usage.CacheReadTokens, 10),
			}
			csvCacheWriteValues(values, cacheCells)
			var inputNote string
			if summary.DataQuality != nil && summary.DataQuality.InputTokensUnavailableRequests > 0 {
				values["input_tokens"] = ""
				inputNote = csvCountNote(language, summary.DataQuality.InputTokensUnavailableRequests, "%d records missing input tokens", "%d 笔缺少输入 Token")
			}
			if summary.BillingMode == model.BillingReconciliationModePerImage {
				values["input_tokens"], values["output_tokens"], values["cache_read_tokens"] = "", "", ""
				csvCacheWriteValues(values, [4]string{})
				if usage.BillableImageMissingRows == 0 {
					values["billable_images"] = csvOptionalCount(usage.BillableImages)
				}
			}
			if usage.BillableSeconds != nil && usage.MissingBillableSeconds == 0 {
				values["billable_seconds"] = usage.BillableSeconds.String()
			}
			values["notes"] = csvNotes(coverage, csvMissingOriginal(language, original), cacheNote, inputNote,
				csvCountNote(language, usage.BillableImageMissingRows, "%d records missing billable images", "%d 笔缺少计费张数"),
				csvCountNote(language, usage.MissingBillableSeconds, "%d records missing billable seconds", "%d 笔缺少计费秒数"))
			values["unit_price"] = csvStatementSummaryUnitPrice(language, summary.UnitPrices)
			if err := writer.Write(csvProjection(columns, values)); err != nil {
				return nil, nil, 0, err
			}
			lineCount++
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return nil, nil, 0, err
	}
	if err := buffered.Flush(); err != nil {
		return nil, nil, 0, err
	}
	if lineCount == 0 {
		return nil, nil, 0, nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, nil, 0, err
	}
	digest, err := streamFileSha256(path)
	if err != nil {
		return nil, nil, 0, err
	}
	return []model.CustomerExportArtifactFile{{
		ObjectKey: "", FileName: "statement-summary.csv", SizeBytes: info.Size(),
		LineCount: lineCount, Sha256: digest,
	}}, []string{path}, lineCount, nil
}

func exportQuotaAmount(value *int64) string {
	if value == nil {
		return ""
	}
	return strconv.FormatInt(*value, 10)
}

// uploadCustomerExportArtifact 把全部分片流式上传到私有导出命名空间；全部
// 成功才发布完整清单；失败保留 staged 引用交由定期清理，不发布部分文件。
func uploadCustomerExportArtifact(ctx context.Context, jobID string, files []model.CustomerExportArtifactFile, paths []string, lines int64) (*model.CustomerExportArtifact, error) {
	store, err := currentExportObjectStore()
	if err != nil {
		return nil, err
	}
	now := common.GetTimestamp()
	artifact := &model.CustomerExportArtifact{
		StoreIdentity: store.ExportIdentity(),
		Files:         make([]model.CustomerExportArtifactFile, 0, len(files)),
		LineCount:     lines,
		GeneratedAt:   now,
		ExpiresAt:     now + int64(customerExportFileRetention.Seconds()),
	}
	for i := range files {
		files[i].ObjectKey = CustomerExportObjectNamespace + "/" + jobID + "/" + files[i].FileName
		artifact.SizeBytes += files[i].SizeBytes
	}
	artifact.Files = files
	if artifact.SizeBytes > customerExportTotalBytes {
		return nil, errCustomerExportBudgetExceeded
	}
	if err := model.StageCustomerExportArtifact(ctx, jobID, artifact); err != nil {
		return nil, err
	}
	for i, file := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := store.ExportPutFile(ctx, file.ObjectKey, "text/csv; charset=utf-8", paths[i], file.SizeBytes); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrCustomerExportStorageUnavailable, err)
		}
		if err := os.Remove(paths[i]); err != nil {
			return nil, err
		}
	}
	return artifact, nil
}

// CSV money is a display conversion of settled quota, never a repricing.
func exportCurrencyAmount(raw string, scope customerExportScopeColumns) string {
	if raw == "" || scope.QuotaPerUnit <= 0 || scope.CurrencyRate <= 0 {
		return ""
	}
	value, err := decimal.NewFromString(raw)
	if err != nil {
		return ""
	}
	if scope.Currency == "TOKENS" {
		return value.String()
	}
	return value.Div(decimal.NewFromFloat(scope.QuotaPerUnit)).Mul(decimal.NewFromFloat(scope.CurrencyRate)).StringFixed(8)
}
