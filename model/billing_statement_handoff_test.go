package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestStatementHandoffAndRestart(t *testing.T) {
	t.Setenv("BILLING_MONTH_MIGRATION", "")
	db := setupPausedBilling(t)
	oldMaster := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = oldMaster })
	require.NoError(t, db.AutoMigrate(&ProviderBillingDiscount{}, &ProviderBillingAudit{}, &ProviderChannelBillingDiscount{}))
	period := channelDiscountPeriod(11, 2026)
	seedLegacyModelDiscount(t, db, period, 104, "model-a", BillingReconciliationModeToken, "0.8", 0, "confirmed", 7)
	ctx := t.Context()
	require.NoError(t, db.AutoMigrate(&CustomerExportJob{}, &SystemTaskLock{}, &billingReportObservation{}))
	lease := SystemTaskLock{Type: BillingComparisonTaskType, TaskID: "handoff", LockedBy: "worker", LockedUntil: nowSeconds() + 60}
	require.NoError(t, db.Create(&lease).Error)
	generation, err := recordStatementPause(ctx, db, nowSeconds())
	require.NoError(t, err)
	require.ErrorIs(t, CompleteStatementHandoff(ctx, lease.TaskID, "stale"), ErrSystemTaskLockLost)
	require.True(t, BillingStatementsPaused())
	require.NoError(t, CompleteStatementHandoff(ctx, lease.TaskID, lease.LockedBy))
	require.False(t, BillingStatementsPaused())
	assert.Equal(t, "0.8", requireSingleChannelDiscount(t, db, period, 104).Discount.String())
	assert.True(t, StatementTaskPaused(SystemTaskTypeLogCleanup))
	assert.False(t, StatementTaskPaused(UsageReportTaskType))
	require.NoError(t, saveBillingComparison(ctx, db, lease.TaskID, lease.LockedBy, generation, func(tx *gorm.DB) error {
		return tx.Create(&billingReportObservation{Maintenance: generation, Start: 1756656000, Attempt: 1, Phase: "initial"}).Error
	}))
	PauseBillingStatements()
	active, err := recordStatementPause(ctx, db, nowSeconds())
	require.NoError(t, err)
	require.Equal(t, generation+1, active)
	require.NoError(t, resumeRecordedHandoff(db, active))
	var count int64
	require.NoError(t, db.Model(&BillingStatementAudit{}).Where("action = ?", "maintenance_end").Count(&count).Error)
	assert.EqualValues(t, 1, count)
	require.False(t, db.Migrator().HasTable("billing_statement_revisions"))
	_, err = BeginBillingStatementMaintenance(ctx, "manual repair", 7)
	require.NoError(t, err)
	PauseBillingStatements()
	require.ErrorIs(t, CompleteStatementHandoff(ctx, lease.TaskID, lease.LockedBy), ErrBillingStatementMaintenanceActive)
	require.True(t, BillingStatementsPaused())
}

func TestStatementHandoffRejectsStaleProof(t *testing.T) {
	db := setupBillingStatementVersionTestDB(t)
	ctx := t.Context()
	const start = int64(1756656000)
	_, draft, err := AcquireBillingStatementDraft(ctx, 11, start, "Asia/Shanghai", 7)
	require.NoError(t, err)
	markDraftPendingWithVector(t, ctx, 11, start, draft)
	input := confirmationFixture(t, draft.DraftPublicId)
	current, err := GetBillingStatementVersion(ctx, draft.ID)
	require.NoError(t, err)
	proof, err := prepareBillingConfirmation(ctx, current, input)
	require.NoError(t, err)
	require.NoError(t, db.Model(&billingReportHead{}).Where("start = ?", start).Update("generation", "replacement").Error)
	require.ErrorIs(t, db.Transaction(func(tx *gorm.DB) error { return proof.validate(tx, current, 7) }), ErrBillingStatementVersionConflict)
	_, published, err := ConfirmBillingStatementVersion(ctx, draft.DraftPublicId, nil, "stale", "", "", 7, input)
	require.ErrorIs(t, err, ErrBillingStatementVersionConflict)
	assert.False(t, published)
	stale, err := GetBillingStatementVersion(ctx, draft.ID)
	require.NoError(t, err)
	assert.Equal(t, BillingStatementVersionInvalid, stale.Status)
	month, err := GetBillingStatementMonthByUserPeriod(ctx, 11, start)
	require.NoError(t, err)
	assert.Nil(t, month.ActiveDraftId)
	assert.Nil(t, month.CurrentVersionId)
	var count int64
	require.NoError(t, db.Model(&BillingStatementAudit{}).Where("action = ?", "confirm").Count(&count).Error)
	assert.Zero(t, count)
}

func TestStatementHandoffRequiresNewAuthorizedReceipt(t *testing.T) {
	t.Setenv("BILLING_MONTH_MIGRATION", "")
	db := setupPausedBilling(t)
	ctx := t.Context()
	require.NoError(t, db.AutoMigrate(&CustomerExportJob{}, &SystemTaskLock{}, &Task{}, &User{}))
	lease := SystemTaskLock{Type: BillingComparisonTaskType, TaskID: "handoff", LockedBy: "worker", LockedUntil: nowSeconds() + 60}
	require.NoError(t, db.Create(&lease).Error)
	_, err := recordStatementPause(ctx, db, nowSeconds())
	require.NoError(t, err)
	require.NoError(t, CompleteStatementHandoff(ctx, lease.TaskID, lease.LockedBy))
	const start = int64(1756656000)
	end := statementMonthEnd(start) - 1
	r, err := GetBillingSourceReview(ctx, 11, start, end)
	require.NoError(t, err)
	evidence := BillingSourceVerification{Fingerprint: r.Fingerprint, BackupEvidence: "backup B-123", RetentionEvidence: "independent ledger R-456"}
	require.ErrorIs(t, RecordBillingSourceVerification(ctx, 11, start, end, evidence, 7), ErrBillingStatementSourceIncomplete)
	require.NoError(t, db.Create(&User{Id: 7, Username: "root-auditor", Role: common.RoleRootUser, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, RecordBillingSourceVerification(ctx, 11, start, end, evidence, 7))
	require.NoError(t, VerifyBillingStatementRetention(ctx, 11, start))
	observeStatementLogFailure(11, start+1)
	require.ErrorIs(t, VerifyBillingStatementRetention(ctx, 11, start), ErrBillingStatementSourceIncomplete)
	require.NoError(t, persistStatementFailures(ctx, db))
	assert.False(t, statementLogFailed(11, start))
	require.ErrorIs(t, VerifyBillingStatementRetention(ctx, 11, start), ErrBillingStatementSourceIncomplete)
	require.ErrorIs(t, RecordBillingSourceVerification(ctx, 11, start, end, evidence, 7), ErrBillingStatementSourceIncomplete)
	require.NoError(t, checkStatementGaps(db, 12, start))
	require.NoError(t, checkStatementGaps(db, 11, end+1))
	observeStatementLogFailure(0, 0)
	require.NoError(t, persistStatementFailures(ctx, db))
	require.ErrorIs(t, checkStatementGaps(db, 12, start), ErrBillingStatementSourceIncomplete)
}
