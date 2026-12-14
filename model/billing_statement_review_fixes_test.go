package model

import (
	"context"
	"fmt"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestBillingStatementTrackedTableMigrationPreservesRevision(t *testing.T) {
	db := setupBillingStatementVersionTestDB(t)
	require.NoError(t, db.AutoMigrate(&Task{}))
	task := Task{UserId: 11, AppID: 3, TaskID: "old-task"}
	require.NoError(t, db.Create(&task).Error)
	scope := "legacy-task"
	require.NoError(t, db.AutoMigrate(&BillingStatementRevision{}))
	require.NoError(t, db.Create(&BillingStatementRevision{Scope: scope}).Error)
	require.NoError(t, db.Table("tasks").Where("id = ?", task.ID).UpdateColumn("private_data", `{}`).Error)
	var revision BillingStatementRevision
	require.NoError(t, db.Where("scope = ?", scope).First(&revision).Error)
	assert.Zero(t, revision.Revision)
}

func TestBillingStatementTaskIdentityChangeInvalidatesDependentMonth(t *testing.T) {
	db := setupBillingStatementVersionTestDB(t)
	require.NoError(t, db.AutoMigrate(&Task{}))
	ctx := context.Background()
	month := int64(1756656000)
	task := Task{UserId: 11, AppID: 3, TaskID: "old-task"}
	require.NoError(t, db.Create(&task).Error)
	require.NoError(t, db.Create(&Log{UserId: 11, TokenId: 3, Type: LogTypeRefund, Quota: 10, CreatedAt: month + 100, Other: `{"task_id":"old-task","model_price":0}`}).Error)
	before, err := GetBillingSourceReview(ctx, 11, month, statementMonthEnd(month)-1)
	require.NoError(t, err)
	require.NoError(t, db.Model(&task).Update("task_id", "new-task").Error)
	after, err := GetBillingSourceReview(ctx, 11, month, statementMonthEnd(month)-1)
	require.NoError(t, err)
	assert.NotEqual(t, before.Fingerprint, after.Fingerprint)
}

func TestBillingStatementMapTaskCreateTracksMissingEvidence(t *testing.T) {
	for _, withModel := range []bool{true, false} {
		t.Run(fmt.Sprint(withModel), func(t *testing.T) {
			db := setupBillingStatementVersionTestDB(t)
			require.NoError(t, db.AutoMigrate(&Task{}))
			month := int64(1756656000)
			require.NoError(t, db.Create(&Log{UserId: 11, TokenId: 3, Type: LogTypeRefund, Quota: 1, CreatedAt: month + 1, Other: `{"task_id":"new-task","model_price":0}`}).Error)
			before, err := GetBillingSourceReview(t.Context(), 11, month, statementMonthEnd(month)-1)
			require.NoError(t, err)
			query := db.Table("tasks")
			if withModel {
				query = db.Model(&Task{})
			}
			require.NoError(t, query.Create(map[string]interface{}{"user_id": 11, "app_id": 3, "task_id": "new-task"}).Error)
			after, err := GetBillingSourceReview(t.Context(), 11, month, statementMonthEnd(month)-1)
			require.NoError(t, err)
			assert.NotEqual(t, before.Fingerprint, after.Fingerprint)
		})
	}
}

func TestBillingStatementMultipleEvidenceBatchesRemainConfirmableUntilChange(t *testing.T) {
	db := setupBillingStatementVersionTestDB(t)
	require.NoError(t, db.AutoMigrate(&Task{}))
	month := int64(1756656000)
	refunds := make([]Log, 501)
	for i := range refunds {
		refunds[i] = Log{UserId: 11, TokenId: 3, Type: LogTypeRefund, Quota: 1, CreatedAt: month + 100, Other: fmt.Sprintf(`{"task_id":"refund-%d","model_price":0}`, i)}
	}
	require.NoError(t, db.CreateInBatches(&refunds, 100).Error)
	before, err := GetBillingSourceReview(t.Context(), 11, month, statementMonthEnd(month)-1)
	require.NoError(t, err)
	repeat, err := GetBillingSourceReview(t.Context(), 11, month, statementMonthEnd(month)-1)
	require.NoError(t, err)
	assert.Equal(t, before.Fingerprint, repeat.Fingerprint)
	require.NoError(t, db.Create(&Task{UserId: 11, AppID: 3, TaskID: "refund-500"}).Error)
	after, err := GetBillingSourceReview(t.Context(), 11, month, statementMonthEnd(month)-1)
	require.NoError(t, err)
	assert.NotEqual(t, before.Fingerprint, after.Fingerprint)
}
