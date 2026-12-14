package model

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCustomerStatementExportReuse(t *testing.T) {
	setupBillingStatementVersionTestDB(t)
	require.NoError(t, DB.AutoMigrate(&User{}))
	require.NoError(t, migrateCustomerExportDB())
	require.NoError(t, DB.Create(&User{Id: 1, Username: "customer", AffCode: "customer", Status: common.UserStatusEnabled, Role: common.RoleAdminUser}).Error)
	require.NoError(t, DB.Create(&User{Id: 2, Username: "admin", AffCode: "admin", Status: common.UserStatusEnabled, Role: common.RoleAdminUser}).Error)
	filters := customerExportTestFilters(1000)
	filters.StatementDraftId = "frozen-1"
	ctx := context.Background()
	source, err := CustomerStatementExportSourceVersion(ctx, 1, CustomerExportJobTypeStatementSummary, filters)
	require.NoError(t, err)
	require.NotEmpty(t, source)
	reuse := CustomerExportReuse{SourceVersion: source, StoreIdentity: "store-a"}
	job, created, err := CreateCustomerExportJob(1, 1, CustomerExportJobTypeStatementSummary, filters, reuse)
	require.NoError(t, err)
	require.True(t, created)
	claimed, err := ClaimNextQueuedCustomerExportJob("runner", common.GetTimestamp()+120, 1800)
	require.NoError(t, err)
	require.Equal(t, job.JobID, claimed.JobID)
	require.NoError(t, FinishCustomerExportJob(job.JobID, "runner", CustomerExportJobStatusSucceeded, "", "", &CustomerExportArtifact{
		SourceVersion: source, StoreIdentity: "store-a", Files: []CustomerExportArtifactFile{}, ExpiresAt: common.GetTimestamp() + 3600,
	}))
	same, created, err := CreateCustomerExportJob(1, 1, CustomerExportJobTypeStatementSummary, filters, reuse)
	require.NoError(t, err)
	assert.False(t, created)
	assert.Equal(t, job.JobID, same.JobID)
	assert.Empty(t, same.ToView().Artifact.SourceVersion, "source proofs are private")
	var count int64
	require.NoError(t, DB.Model(&CustomerExportJob{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	require.NoError(t, DB.Model(&CustomerExportSlot{}).Where("job_id <> ?", "").Count(&count).Error)
	assert.Zero(t, count, "reuse never occupies the queue")

	for _, tc := range []struct {
		name          string
		actor, target int
		filters       CustomerExportFilters
		reuse         CustomerExportReuse
	}{
		{"different owner", 2, 1, filters, reuse},
		{"different customer", 1, 2, filters, reuse},
		{"different month", 1, 1, customerExportTestFilters(3000), reuse},
		{"different language", 1, 1, func() CustomerExportFilters { f := filters; f.Language = "en"; return f }(), reuse},
		{"different currency", 1, 1, func() CustomerExportFilters { f := filters; f.Currency = "CNY"; f.CurrencyRate = 7; return f }(), reuse},
		{"different store", 1, 1, filters, CustomerExportReuse{SourceVersion: source, StoreIdentity: "store-b"}},
		{"unverified source", 1, 1, filters, CustomerExportReuse{StoreIdentity: "store-a"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			next, created, err := CreateCustomerExportJob(tc.actor, tc.target, CustomerExportJobTypeStatementSummary, tc.filters, tc.reuse)
			require.NoError(t, err)
			assert.True(t, created)
			assert.NotEqual(t, job.JobID, next.JobID)
			_, err = CancelCustomerExportJob(next.JobID, tc.actor)
			require.NoError(t, err)
		})
	}

	filters.StatementDraftId = "frozen-2"
	changed, err := CustomerStatementExportSourceVersion(ctx, 1, CustomerExportJobTypeStatementSummary, filters)
	require.NoError(t, err)
	assert.NotEqual(t, source, changed)
	next, created, err := CreateCustomerExportJob(1, 1, CustomerExportJobTypeStatementSummary, filters, CustomerExportReuse{SourceVersion: changed, StoreIdentity: "store-a"})
	require.NoError(t, err)
	assert.True(t, created)
	assert.NotEqual(t, job.JobID, next.JobID)
	_, err = CancelCustomerExportJob(next.JobID, 1)
	require.NoError(t, err)

	filters.StatementDraftId = "frozen-1"
	require.NoError(t, DB.Model(&CustomerExportJob{}).Where("job_id = ?", job.JobID).Update("expires_at", common.GetTimestamp()-1).Error)
	_, created, err = CreateCustomerExportJob(1, 1, CustomerExportJobTypeStatementSummary, filters, reuse)
	require.NoError(t, err)
	assert.True(t, created, "expired deliverables must be regenerated")
}

func TestCustomerStatementExportMutableSourceCannotBeReused(t *testing.T) {
	db := setupBillingStatementVersionTestDB(t)
	require.NoError(t, db.AutoMigrate(&Task{}))
	filters := customerExportTestFilters(1000)
	for _, kind := range []string{CustomerExportJobTypeStatementDetails, CustomerExportJobTypeStatementSummary} {
		source, err := CustomerStatementExportSourceVersion(t.Context(), 1, kind, filters)
		require.NoError(t, err)
		assert.Empty(t, source)
		require.NoError(t, db.Create(&Log{UserId: 1, Type: LogTypeConsume, CreatedAt: 1100, Quota: 10}).Error)
		require.NoError(t, db.Create(&Task{UserId: 1, AppID: 40, TaskID: kind, Quota: 100}).Error)
		source, err = CustomerStatementExportSourceVersion(t.Context(), 1, kind, filters)
		require.NoError(t, err)
		assert.Empty(t, source)
	}
}
