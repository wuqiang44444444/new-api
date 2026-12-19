package model

import (
	"context"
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
	db := setupBillingStatementTestDB(t)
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

func TestStatementPauseStartupAndManualRefund(t *testing.T) {
	db := setupPausedBilling(t)
	previous := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = previous })
	require.False(t, statementCallbacksRegistered(db))
	require.NoError(t, db.AutoMigrate(&ProviderBillingDiscount{}, &ProviderBillingAudit{}, &ProviderChannelBillingDiscount{}))
	period := channelDiscountPeriod(time.November, 2026)
	original := Log{UserId: 7, TokenId: 4, ChannelId: 104, ModelName: "model-a", Type: LogTypeConsume, CreatedAt: period - 100, Quota: 87, Other: `{"contract_name":"annual","contract_discount":0.5,"statement_snapshot":{"billing_mode":"per_second"}}`}
	require.NoError(t, db.Create(&original).Error)
	refund := Log{UserId: 7, TokenId: 4, ChannelId: 104, ModelName: "model-a", Type: LogTypeRefund, CreatedAt: period + 20, Quota: 87, Other: fmt.Sprintf(`{"admin_info":{"original_preauth_log_id":%d}}`, original.Id)}
	require.NoError(t, db.Create(&refund).Error)

	const existing = "idx_logs_user_type_created_at"
	require.NoError(t, db.Table("logs").Migrator().CreateIndex(&billingStatementLogIndex{}, existing))
	require.NoError(t, migrateBillingStatementLogIndex(db))
	assert.True(t, db.Migrator().HasIndex(&Log{}, existing))
	assert.False(t, db.Migrator().HasIndex(&Log{}, "idx_logs_user_type_token_cursor"))
	assert.True(t, db.Migrator().HasIndex(&Log{}, "idx_created_at_id"))

	ctx := t.Context()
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

func statementCallbacksRegistered(db *gorm.DB) bool {
	return db != nil && (db.Callback().Create().Get("billing_statement:created") != nil ||
		db.Callback().Update().Get("billing_statement:before_update") != nil ||
		db.Callback().Update().Get("billing_statement:updated") != nil ||
		db.Callback().Delete().Get("billing_statement:before_delete") != nil ||
		db.Callback().Delete().Get("billing_statement:deleted") != nil)
}
