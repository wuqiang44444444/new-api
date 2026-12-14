package model

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupPausedBilling(t *testing.T) *gorm.DB {
	t.Helper()
	original := BillingStatementsPaused()
	t.Cleanup(func() { statementPause.Store(original) })
	PauseBillingStatements()
	db := setupBillingStatementVersionTestDB(t)
	require.False(t, statementCallbacksRegistered(db))
	return db
}

func TestStatementPauseWriterDoesNotWaitForBilling(t *testing.T) {
	db := setupPausedBilling(t)
	require.NoError(t, db.AutoMigrate(&BillingStatementRevision{}))
	require.NoError(t, db.AutoMigrate(&Task{}, &TaskBillingDelivery{}, &User{}, &Channel{}))
	oldExport := common.DataExportEnabled
	common.DataExportEnabled = false
	t.Cleanup(func() { common.DataExportEnabled = oldExport })
	require.NoError(t, db.Create(&User{Id: 6, Username: "pause-test", Quota: 950}).Error)
	require.NoError(t, db.Create(&Channel{Id: 8}).Error)
	require.NoError(t, db.Create(&BillingStatementRevision{Scope: "ev:6:0", Revision: 42}).Error)
	if db.Dialector.Name() != "sqlite" {
		// Hold the former hot row across log inserts and a real delivery. A regression
		// cannot pass by swallowing a failed revision update after the savepoint.
		tx := db.Begin()
		require.NoError(t, tx.Error)
		defer tx.Rollback()
		require.NoError(t, tx.Model(&BillingStatementRevision{}).Where("scope = ?", "ev:6:0").UpdateColumn("revision", 43).Error)
		require.NoError(t, tx.Model(&BillingStatementMaintenance{}).Where("id = ?", billingStatementMaintenanceRowID).UpdateColumn("generation", 43).Error)
	}
	recorder := &migrationSQLRecorder{}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	DB = db.Session(&gorm.Session{Logger: recorder, Context: ctx})
	LOG_DB = DB
	for _, kind := range []int{LogTypeConsume, LogTypeRefund} {
		require.NoError(t, createLog(&Log{UserId: 6, Type: kind, Quota: 25, CreatedAt: 1700000000, Other: `{"statement_original_quota":25}`}))
	}
	task := Task{TaskID: "pause-check", UserId: 6, AppID: 1, ChannelId: 8, Quota: 80}
	require.NoError(t, DB.Create(&task).Error)
	require.NoError(t, DB.Model(&task).Update("quota", 50).Error)
	event := TaskBillingDelivery{TaskRowID: task.ID, Event: "create", AfterQuota: 50, CreatedAt: 1700000001}
	require.NoError(t, DB.Create(&event).Error)
	for range 2 {
		require.NoError(t, DeliverTaskBillingLog(ctx, event.ID, func(row *Task, e TaskBillingDelivery) (*Log, error) {
			return &Log{UserId: row.UserId, ChannelId: row.ChannelId, Type: LogTypeConsume, Quota: e.AfterQuota}, nil
		}))
	}
	var duplicate Log
	require.NoError(t, db.First(&duplicate).Error)
	require.Error(t, createLog(&duplicate))
	failure := errors.New("write failed")
	require.ErrorIs(t, trackBillingStatementLogWriteFailure(&Log{UserId: 6, Type: LogTypeConsume}, failure), failure)
	recorder.mu.Lock()
	statements := strings.ToLower(strings.Join(recorder.statements, "\n"))
	recorder.mu.Unlock()
	assert.NotContains(t, statements, "billing_statement_")
	assert.NotContains(t, statements, "savepoint")
	var logs []Log
	require.NoError(t, db.Order("id").Find(&logs).Error)
	require.Len(t, logs, 3)
	assert.Equal(t, LogTypeRefund, logs[1].Type)
	assert.JSONEq(t, `{"statement_original_quota":25}`, logs[0].Other)
	assert.Equal(t, int64(1700000001), logs[2].CreatedAt)
	assert.Equal(t, 50, logs[2].Quota)
	var user User
	require.NoError(t, db.First(&user, 6).Error)
	assert.EqualValues(t, 950, user.Quota)
	assert.EqualValues(t, 50, user.UsedQuota)
	assert.EqualValues(t, 1, user.RequestCount)
	require.NoError(t, db.First(&event, event.ID).Error)
	assert.Positive(t, event.DeliveredAt)
}

func TestStatementPauseAuditAndProtectedHistory(t *testing.T) {
	db := setupPausedBilling(t)
	ctx := t.Context()
	// Local protection is authoritative before audit success and after an external exit.
	require.NoError(t, db.Create(&BillingStatementVersion{DraftPublicId: "old", Status: BillingStatementVersionConfirmed}).Error)
	require.NoError(t, db.Create(&BillingStatementVersion{DraftPublicId: "unsafe", Status: BillingStatementVersionPending}).Error)
	var initial BillingStatementMaintenance
	require.NoError(t, db.First(&initial).Error)
	for _, started := range []int64{1700000000, 1700000050} {
		generation, err := recordStatementPause(ctx, db, started)
		require.NoError(t, err)
		assert.Equal(t, initial.Generation+1, generation)
	}
	var audits []BillingStatementAudit
	require.NoError(t, db.Find(&audits).Error)
	require.Len(t, audits, 1)
	assert.Contains(t, audits[0].Result, "started_at=1700000000")
	_, err := EndBillingStatementMaintenance(ctx, initial.Generation+1, "incorrect exit", 1)
	require.ErrorIs(t, err, ErrBillingStatementMaintenanceActive)
	require.NoError(t, db.Model(&initial).Updates(map[string]any{"enabled": false}).Error)
	_, _, err = AcquireBillingStatementDraft(ctx, 6, 1, "Asia/Shanghai", 1)
	require.ErrorIs(t, err, ErrBillingStatementMaintenanceActive)
	_, _, err = ConfirmBillingStatementVersion(ctx, "unsafe", nil, "", "", "", 1)
	require.ErrorIs(t, err, ErrBillingStatementMaintenanceActive)
	old, committed, err := ConfirmBillingStatementVersion(ctx, "old", nil, "", "", "", 1)
	require.NoError(t, err)
	assert.False(t, committed)
	assert.Equal(t, "old", old.DraftPublicId)
	generation, err := recordStatementPause(ctx, db, 1700000060)
	require.NoError(t, err)
	assert.Equal(t, initial.Generation+2, generation)
	var reopened BillingStatementAudit
	require.NoError(t, db.Last(&reopened).Error)
	assert.Contains(t, reopened.Result, "started_at=1700000000")
	require.NoError(t, db.Model(&initial).Updates(map[string]any{"enabled": true, "reason": "other owner"}).Error)
	_, err = recordStatementPause(ctx, db, 1700000070)
	require.Error(t, err)
	require.NoError(t, db.First(&initial).Error)
	assert.Equal(t, "other owner", initial.Reason)
	// Losing the audit must roll back the maintenance transition too.
	require.NoError(t, db.Model(&initial).Update("enabled", false).Error)
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:reject_statement_audit", func(tx *gorm.DB) {
		if tx.Statement.Table == (BillingStatementAudit{}).TableName() {
			tx.AddError(errors.New("audit rejected"))
		}
	}))
	_, err = recordStatementPause(ctx, db, 1700000075)
	require.ErrorContains(t, err, "audit rejected")
	var unchanged BillingStatementMaintenance
	require.NoError(t, db.First(&unchanged).Error)
	assert.False(t, unchanged.Enabled)
	assert.Equal(t, generation, unchanged.Generation)
	require.NoError(t, db.Migrator().DropTable(&BillingStatementMaintenance{}))
	_, err = recordStatementPause(ctx, db, 1700000080)
	require.Error(t, err)
	require.NoError(t, createLog(&Log{UserId: 6, Type: LogTypeConsume, Quota: 37, CreatedAt: 1}))
	_, err = DeleteOldLogBatch(ctx, 2, 10)
	require.ErrorIs(t, err, ErrBillingStatementMaintenanceActive)
	var count int64
	require.NoError(t, db.Model(&Log{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

func TestStatementPausePreservesCoverageAndQueuedWork(t *testing.T) {
	db := setupPausedBilling(t)
	ctx := t.Context()
	require.NoError(t, db.AutoMigrate(&SystemTask{}, &SystemTaskLock{}))
	require.NoError(t, migrateCustomerExportDB())
	start := naturalMonthStartAt(1700000000)
	require.NoError(t, upsertBillingStatementRetentionTx(db, 6, start, BillingStatementRetentionPartial, "gap", 1700000001))
	partial, err := dailyReportKnownLogCleanup(ctx, db, start)
	require.NoError(t, err)
	assert.True(t, partial)
	require.ErrorIs(t, RequestBillingReportRebuild(ctx, "2026-12-01"), ErrBillingStatementMaintenanceActive)
	require.ErrorIs(t, PublishDailyReportStages(ctx, nil, "task", "runner"), ErrBillingStatementMaintenanceActive)
	for _, kind := range []string{SystemTaskTypeLogCleanup, UsageReportTaskType, SystemTaskTypeUsageReportMail} {
		_, err := CreateSystemTask(kind, nil, nil)
		require.ErrorIs(t, err, ErrBillingStatementMaintenanceActive)
		stale := SystemTask{Type: kind, Status: SystemTaskStatusPending, TaskID: kind}
		require.NoError(t, db.Create(&stale).Error)
		_, ok, err := ClaimSystemTask(stale.ID, kind, "runner", nowSeconds()+120)
		require.NoError(t, err)
		assert.False(t, ok)
	}
	funds, err := CreateSystemTask(SystemTaskTypeTaskFundGuarantee, nil, nil)
	require.NoError(t, err)
	_, claimed, err := ClaimSystemTask(funds.ID, funds.Type, "runner", nowSeconds()+120)
	require.NoError(t, err)
	require.True(t, claimed)
	_, _, err = CreateCustomerExportJob(6, 6, CustomerExportJobTypeStatementDetails, CustomerExportFilters{})
	require.ErrorIs(t, err, ErrBillingStatementMaintenanceActive)
	for slot := 1; slot <= CustomerExportSlotCount; slot++ {
		key := customerExportActiveKey(5 + slot)
		frozen := CustomerExportJob{JobID: fmt.Sprintf("prior-%d", slot), UserId: 5 + slot, JobType: CustomerExportJobTypeStatementDetails, Status: CustomerExportJobStatusQueued, CreatedAt: 1, UpdatedAt: 1, ActiveKey: &key, SlotId: int64(slot)}
		if slot == 2 {
			frozen.Status, frozen.LeaseUntil = CustomerExportJobStatusRunning, 1
		}
		require.NoError(t, db.Create(&frozen).Error)
		require.NoError(t, db.Model(&CustomerExportSlot{}).Where("id = ?", slot).Update("job_id", frozen.JobID).Error)
	}
	recovered, err := RecoverInterruptedCustomerExportJobs(nowSeconds())
	require.NoError(t, err)
	assert.Zero(t, recovered)
	logs, _, err := CreateCustomerExportJob(6, 6, CustomerExportJobTypeUsageLogs, CustomerExportFilters{})
	require.NoError(t, err)
	next, err := ClaimNextQueuedCustomerExportJob("runner", nowSeconds()+120, 60)
	require.NoError(t, err)
	require.NotNil(t, next)
	assert.Equal(t, logs.JobID, next.JobID)
	assert.False(t, next.ToView().Paused)
	n, err := CountQueuedCustomerExportJobs()
	require.NoError(t, err)
	assert.Zero(t, n)
	var frozen []CustomerExportJob
	require.NoError(t, db.Where("job_type = ?", CustomerExportJobTypeStatementDetails).Order("id").Find(&frozen).Error)
	require.Len(t, frozen, CustomerExportSlotCount)
	assert.Equal(t, CustomerExportJobStatusQueued, frozen[0].Status)
	assert.Equal(t, CustomerExportJobStatusRunning, frozen[1].Status)
	for _, job := range frozen {
		assert.True(t, job.ToView().Paused)
		assert.Nil(t, job.ActiveKey)
		assert.Zero(t, job.SlotId)
	}
	require.NoError(t, FinishCustomerExportJob(next.JobID, "runner", CustomerExportJobStatusSucceeded, "", "", nil))
	expired := CustomerExportJob{JobID: "expired", JobType: CustomerExportJobTypeStatementSummary, Status: CustomerExportJobStatusSucceeded, Artifact: "{}", ExpiresAt: 1}
	require.NoError(t, db.Create(&expired).Error)
	_, err = ExpireCustomerExportArtifacts(nowSeconds())
	require.NoError(t, err)
	cleanup, err := FindExpiredCustomerExportArtifacts(10)
	require.NoError(t, err)
	assert.Empty(t, cleanup)
	require.NoError(t, db.First(&expired, expired.ID).Error)
	assert.Equal(t, CustomerExportJobStatusExpired, expired.Status)
	assert.Equal(t, "{}", expired.Artifact)
}

func TestStatementPauseReadsOnlyPublishedDays(t *testing.T) {
	db := setupPausedBilling(t)
	require.NoError(t, db.AutoMigrate(&billingReportGeneration{}, &billingReportHead{}, &dailyReportRetry{}))
	start := time.Date(2025, 11, 9, 0, 0, 0, 0, UsageAnalyticsZone()).Unix()
	row := billingReportGeneration{ID: strings.Repeat("a", BillingReportGenerationIDLength), Start: start, AsOf: start + billingReportDaySeconds + dailyReportCloseDelay, Published: true, OriginalReplayVersion: CustomerOriginalReplayVersion, DetailProjectionVersion: CustomerBillingDetailProjectionVersion}
	require.NoError(t, db.Create(&row).Error)
	require.NoError(t, db.Create(&billingReportHead{Start: start, Generation: row.ID}).Error)
	// An unpublished day must stay missing, even if no raw data can be read.
	require.NoError(t, db.Migrator().DropTable(&Log{}))
	_, report, err := ResolveBillingReport(t.Context(), start, start+2*billingReportDaySeconds-1, "")
	require.NoError(t, err)
	assert.True(t, report.Paused)
	assert.Equal(t, row.ID, report.Version)
	assert.Equal(t, 1, report.PublishedDays)
	assert.Equal(t, "2025-11-09", report.LastPublishedDay)
	assert.Equal(t, []string{"2025-11-10"}, report.MissingDays)
}

func TestStatementPauseStartupAndManualRefund(t *testing.T) {
	db := setupPausedBilling(t)
	previous := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = previous })
	require.False(t, statementCallbacksRegistered(db))
	require.NoError(t, db.AutoMigrate(&ProviderBillingDiscount{}, &ProviderBillingAudit{}, &ProviderChannelBillingDiscount{}))
	period := channelDiscountPeriod(time.November, 2026)
	legacy := seedLegacyModelDiscount(t, db, period, 104, "model-a", BillingReconciliationModeToken, "0.8", 0, "confirmed", 7)
	original := Log{UserId: 7, TokenId: 4, ChannelId: 104, ModelName: "model-a", Type: LogTypeConsume, CreatedAt: period - 100, Quota: 87, Other: `{"contract_name":"annual","contract_discount":0.5,"statement_snapshot":{"billing_mode":"per_second"}}`}
	require.NoError(t, db.Create(&original).Error)
	refund := Log{UserId: 7, TokenId: 4, ChannelId: 104, ModelName: "model-a", Type: LogTypeRefund, CreatedAt: period + 20, Quota: 87, Other: fmt.Sprintf(`{"admin_info":{"original_preauth_log_id":%d}}`, original.Id)}
	require.NoError(t, db.Create(&refund).Error)
	require.NoError(t, InitProviderChannelBillingDiscounts())
	var count int64
	require.NoError(t, db.Model(&ProviderChannelBillingDiscount{}).Count(&count).Error)
	assert.Zero(t, count)
	var preserved ProviderBillingDiscount
	require.NoError(t, db.First(&preserved, legacy.Id).Error)
	assert.True(t, legacy.Discount.Equal(preserved.Discount))

	const existing = "idx_logs_user_type_created_at"
	require.NoError(t, db.Table("logs").Migrator().CreateIndex(&billingStatementLogIndex{}, existing))
	require.NoError(t, migrateBillingStatementLogIndex(db))
	assert.True(t, db.Migrator().HasIndex(&Log{}, existing))
	assert.False(t, db.Migrator().HasIndex(&Log{}, "idx_logs_user_type_token_cursor"))
	assert.True(t, db.Migrator().HasIndex(&Log{}, "idx_created_at_id"))

	ctx := t.Context()
	require.ErrorIs(t, RecordBillingSourceReviewDecision(ctx, 7, period, period+100, BillingSourceReviewDecision{}, 7), ErrBillingStatementMaintenanceActive)
	require.ErrorIs(t, RecordBillingSourceVerification(ctx, 7, period, period+100, BillingSourceVerification{}, 7), ErrBillingStatementMaintenanceActive)
	batch, err := NextCustomerExportLogBatch(ctx, CustomerExportBatchParams{UserId: 7, StartTimestamp: period, EndTimestamp: period + 100, Limit: 10})
	require.NoError(t, err)
	recorder := &migrationSQLRecorder{}
	DB = db.Session(&gorm.Session{Logger: recorder})
	LOG_DB = DB
	rows, err := BuildCustomerExportRows(ctx, batch, "", "", nil)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "refund", rows[0].EventType)
	assert.EqualValues(t, 87, rows[0].Quota)
	assert.Equal(t, BillingReconciliationModeUnknown, rows[0].BillingMode)
	assert.Empty(t, rows[0].ContractName)
	assert.Empty(t, rows[0].OriginalEstimate)
	assert.Empty(t, recorder.statements, "manual refund must not trigger a historical scan")
}

// Legacy fixture only. Production never creates or updates this table.
type BillingStatementRevision struct {
	ID         int64  `json:"id" gorm:"primary_key"`
	Scope      string `json:"scope" gorm:"type:varchar(128);uniqueIndex"`
	Revision   int64  `json:"revision" gorm:"bigint;default:0"`
	Generation int64  `json:"generation" gorm:"bigint;default:1"` // 代际：备份恢复/维护后递增，防止旧草稿误通过
	UpdatedAt  int64  `json:"updated_at" gorm:"bigint"`
}

func (BillingStatementRevision) TableName() string { return "billing_statement_revisions" }
