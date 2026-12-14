package model

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSourceFailureDoesNotWriteBillingTables(t *testing.T) {
	db := setupBillingStatementVersionTestDB(t)
	require.NoError(t, db.AutoMigrate(&Task{}))
	const start, end = int64(1785513600), int64(1788191999)
	require.NoError(t, upsertBillingStatementRetentionTx(db, 91, start, BillingStatementRetentionPartial, billingStatementSourceLogWriteFailed, nowSeconds()))
	report, err := GetBillingSourceReview(t.Context(), 91, start, end)
	require.NoError(t, err)
	err = RecordBillingSourceVerification(t.Context(), 91, start, end, BillingSourceVerification{Fingerprint: report.Fingerprint, BackupEvidence: "backup", RetentionEvidence: "retention"}, 1)
	require.ErrorIs(t, err, ErrBillingStatementSourceIncomplete)
	require.NoError(t, db.Migrator().DropTable(&BillingStatementMaintenance{}, &BillingStatementRetention{}))
	original := Log{UserId: 91, Type: LogTypeConsume, Quota: 17, CreatedAt: start + 1}
	require.NoError(t, db.Create(&original).Error)
	require.NoError(t, db.Model(&original).Update("quota", 18).Error)
	require.NoError(t, db.Create(&Task{UserId: 91, AppID: 1, TaskID: "online"}).Error)
	var stored Log
	require.NoError(t, db.First(&stored, original.Id).Error)
	assert.Equal(t, 18, stored.Quota)
}

func TestSourceVerificationRejectsLogWriteFailureAfterScan(t *testing.T) {
	db := setupBillingStatementVersionTestDB(t)
	require.NoError(t, db.AutoMigrate(&Task{}))
	ctx := context.Background()
	const start, end = int64(1785513600), int64(1788191999)
	require.NoError(t, upsertBillingStatementRetentionTx(db, 91, start, BillingStatementRetentionPartial, "earlier failure", nowSeconds()))
	report, err := GetBillingSourceReview(ctx, 91, start, end)
	require.NoError(t, err)
	writeErr := errors.New("source write rejected")
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:reject_missing_source", func(tx *gorm.DB) {
		if tx.Statement.Table == "logs" {
			tx.AddError(writeErr)
		}
	}))
	t.Cleanup(func() { _ = db.Callback().Create().Remove("test:reject_missing_source") })
	finishedTasks, injected := false, false
	var observedErr error
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:missing_source_after_scan", func(tx *gorm.DB) {
		if tx.Statement.Table == "tasks" && tx.RowsAffected == 0 {
			finishedTasks = true
		}
		if finishedTasks && !injected && tx.Statement.Table == "billing_statement_maintenance" {
			injected = true
			observedErr = createLog(&Log{UserId: 91, TokenId: 40, Type: LogTypeConsume, Quota: 17, CreatedAt: start + 1})
		}
	}))
	t.Cleanup(func() { _ = db.Callback().Query().Remove("test:missing_source_after_scan") })
	err = RecordBillingSourceVerification(ctx, 91, start, end, BillingSourceVerification{Fingerprint: report.Fingerprint, BackupEvidence: "fixture backup", RetentionEvidence: "fixture retention"}, 1)
	require.True(t, injected)
	assert.ErrorIs(t, observedErr, writeErr)
	assert.ErrorIs(t, err, ErrBillingStatementSourceIncomplete)
	retention, err := GetBillingStatementRetention(ctx, 91, start)
	require.NoError(t, err)
	require.NotNil(t, retention)
	assert.Equal(t, BillingStatementRetentionPartial, retention.Status)
	var count int64
	require.NoError(t, db.Model(&Log{}).Count(&count).Error)
	assert.Zero(t, count, "the failed log write must not be replayed")
	require.NoError(t, db.Model(&BillingStatementAudit{}).Where("action = ?", "verify_source_retention").Count(&count).Error)
	assert.Zero(t, count, "stale verification must not append a success audit")
}
