package model

import (
	"context"
	"errors"
)

var ErrCustomerExportCancelled = errors.New("customer export cancelled")

// CheckCustomerExportExecution fences both the worker and its current authority.
// Expired leases cannot be resurrected, even before recovery has run.
func CheckCustomerExportExecution(ctx context.Context, jobID, executor string, now int64) error {
	var job CustomerExportJob
	if err := DB.WithContext(ctx).Where("job_id = ?", jobID).First(&job).Error; err != nil {
		return err
	}
	if job.Executor != executor || job.LeaseUntil <= now ||
		(job.Status != CustomerExportJobStatusRunning && job.Status != CustomerExportJobStatusCancelWait) {
		return ErrCustomerExportStateConflict
	}
	if job.CancelRequested {
		return ErrCustomerExportCancelled
	}
	if err := AuthorizeCustomerExportJob(ctx, &job); err != nil {
		return err
	}
	if job.LeaseUntil >= now+119 {
		return nil
	}
	result := DB.WithContext(ctx).Model(&CustomerExportJob{}).
		Where("job_id = ? AND executor = ? AND status = ? AND lease_until > ? AND cancel_requested = ?", jobID, executor, CustomerExportJobStatusRunning, now, false).
		Updates(map[string]any{"lease_until": now + 120, "updated_at": now})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrCustomerExportStateConflict
	}
	return nil
}
