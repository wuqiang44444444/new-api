package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStatementArchiveRecoveryFencesStaleWorkerAndBoundsAttempts(t *testing.T) {
	setupCustomerExportTestDB(t)
	filters := customerExportTestFilters(1000)
	draft := ""
	filters.ArchiveDraftId = &draft
	filters.ArchiveSourceJobID = "source"
	archive, _, err := CreateCustomerExportJob(1, 1, CustomerExportJobTypeStatementArchive, filters)
	require.NoError(t, err)
	normal, _, err := CreateCustomerExportJob(2, 2, CustomerExportJobTypeUsageLogs, customerExportTestFilters(1000))
	require.NoError(t, err)
	now := common.GetTimestamp()
	data, err := ClaimQueuedDataExport("data", now+120, 1800)
	require.NoError(t, err)
	require.NotNil(t, data)
	assert.Equal(t, normal.JobID, data.JobID)
	var old *CustomerExportJob
	for i, worker := range []string{"first", "second", "last"} {
		job, err := ClaimNextQueuedCustomerExportJob(worker, now+120, 1800)
		require.NoError(t, err)
		require.NotNil(t, job)
		require.Equal(t, archive.JobID, job.JobID)
		require.NotNil(t, job.DecodeProgress().Archive)
		assert.Equal(t, i+1, job.DecodeProgress().Archive.Attempts)
		if old != nil {
			assert.ErrorIs(t, StageStatementArchive(t.Context(), old, &CustomerExportArtifact{}), ErrCustomerExportStateConflict)
			queued, err := RequeueStatementArchive(t.Context(), old, now, false)
			require.NoError(t, err)
			assert.False(t, queued)
			require.NotNil(t, job.DecodeArtifact())
			assert.Equal(t, "source", job.DecodeArtifact().SourceVersion)
		}
		require.NoError(t, StageStatementArchive(t.Context(), job, &CustomerExportArtifact{SourceVersion: "source"}))
		require.NoError(t, DB.Model(job).Update("lease_until", now-1).Error)
		recovered, err := RecoverInterruptedCustomerExportJobs(now)
		require.NoError(t, err)
		assert.EqualValues(t, 1, recovered)
		old = job
	}
	finished, err := GetCustomerExportJob(archive.JobID)
	require.NoError(t, err)
	assert.Equal(t, CustomerExportJobStatusFailed, finished.Status)
	assert.Nil(t, finished.ToView().Artifact)
	_, created, err := CreateCustomerExportJob(1, 1, CustomerExportJobTypeStatementArchive, filters)
	require.NoError(t, err)
	assert.True(t, created)
}
