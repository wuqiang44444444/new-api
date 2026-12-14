package model

import (
	"context"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// StageStatementArchive fences the manifest to this lease, including the
// interval between uploading the last block and committing the block list.
func StageStatementArchive(ctx context.Context, job *CustomerExportJob, artifact *CustomerExportArtifact) error {
	raw, err := common.Marshal(artifact)
	if err != nil {
		return err
	}
	result := DB.WithContext(ctx).Model(&CustomerExportJob{}).
		Where("job_id = ? AND job_type = ? AND executor = ? AND status = ? AND cancel_requested = ? AND lease_until > ?",
			job.JobID, CustomerExportJobTypeStatementArchive, job.Executor, CustomerExportJobStatusRunning, false, common.GetTimestamp()).
		Updates(map[string]any{"artifact": string(raw), "updated_at": common.GetTimestamp()})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		// MySQL can report zero affected rows for an unchanged retry manifest.
		return CheckCustomerExportExecution(ctx, job.JobID, job.Executor, common.GetTimestamp())
	}
	return nil
}

// RequeueStatementArchive preserves the original reservation and uncommitted
// block reference. Never let a stale owner requeue a newer execution.
func RequeueStatementArchive(ctx context.Context, job *CustomerExportJob, now int64, expired bool) (bool, error) {
	query := runnableCustomerExports(DB.WithContext(ctx).Model(&CustomerExportJob{})).
		Where("job_id = ? AND job_type = ? AND executor = ? AND status = ? AND cancel_requested = ?",
			job.JobID, CustomerExportJobTypeStatementArchive, job.Executor, CustomerExportJobStatusRunning, false)
	if expired {
		query = query.Where("lease_until < ?", now)
	} else {
		query = query.Where("lease_until > ?", now)
	}
	result := query.Updates(map[string]any{"status": CustomerExportJobStatusQueued, "lease_until": 0, "executor": "", "updated_at": now})
	return result.RowsAffected == 1, result.Error
}

func recordArchiveAttempt(tx *gorm.DB, jobID string) error {
	var job CustomerExportJob
	if err := tx.Select("progress").Where("job_id = ?", jobID).Take(&job).Error; err != nil {
		return err
	}
	progress := job.DecodeProgress()
	if progress.Archive == nil {
		progress.Archive = &CustomerExportArchiveProgress{}
	}
	progress.Archive.Attempts++
	raw, err := common.Marshal(progress)
	if err != nil {
		return err
	}
	return tx.Model(&CustomerExportJob{}).Where("job_id = ?", jobID).Update("progress", string(raw)).Error
}

func (job *CustomerExportJob) CanRetryArchive() bool {
	progress := job.DecodeProgress().Archive
	return progress == nil || progress.Attempts < 3
}

// Only a confirmed missing object invalidates an otherwise reusable ZIP.
func ExpireMissingStatementArchive(ctx context.Context, job *CustomerExportJob) error {
	return DB.WithContext(ctx).Model(&CustomerExportJob{}).
		Where("job_id = ? AND job_type = ? AND status = ? AND user_id = ? AND artifact = ?", job.JobID, CustomerExportJobTypeStatementArchive, CustomerExportJobStatusSucceeded, job.UserId, job.Artifact).
		Updates(map[string]any{"status": CustomerExportJobStatusExpired, "updated_at": common.GetTimestamp()}).Error
}
