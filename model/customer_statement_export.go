package model

import (
	"context"

	"github.com/QuantumNous/new-api/common"
)

// SaveCustomerExportArtifact fences both the pending reference before PUT
// and the cursor and manifest committed after upload.
func SaveCustomerExportArtifact(ctx context.Context, jobID, executor string, artifact *CustomerExportArtifact, committedFile bool) error {
	raw, err := common.Marshal(artifact)
	if err != nil {
		return err
	}
	updates := map[string]any{"artifact": string(raw), "updated_at": common.GetTimestamp()}
	if committedFile {
		progress, err := common.Marshal(CustomerExportProgress{
			Scanned: artifact.LineCount, Matched: artifact.LineCount, Written: artifact.LineCount,
			Files: int64(len(artifact.Files)), CommittedAt: common.GetTimestamp(),
		})
		if err != nil {
			return err
		}
		updates["progress"] = string(progress)
	}
	result := DB.WithContext(ctx).Model(&CustomerExportJob{}).
		Where("job_id = ? AND executor = ? AND status = ? AND cancel_requested = ? AND lease_until > ?",
			jobID, executor, CustomerExportJobStatusRunning, false, common.GetTimestamp()).Updates(updates)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrCustomerExportStateConflict
	}
	return nil
}

func PauseCustomerStatementExport(ctx context.Context, jobID, executor string, now int64, expired, pressure bool) error {
	var job CustomerExportJob
	if err := DB.WithContext(ctx).Select("progress").Where("job_id = ?", jobID).Take(&job).Error; err != nil {
		return err
	}
	progress := job.DecodeProgress()
	progress.WaitingE = pressure
	raw, err := common.Marshal(progress)
	if err != nil {
		return err
	}
	query := DB.WithContext(ctx).Model(&CustomerExportJob{}).
		Where("job_id = ? AND job_type = ? AND executor = ? AND status = ? AND cancel_requested = ?",
			jobID, CustomerExportJobTypeConsumption, executor, CustomerExportJobStatusRunning, false)
	if expired {
		query = query.Where("lease_until < ?", now)
	} else {
		query = query.Where("lease_until > ?", now)
	}
	result := query.Updates(map[string]any{
		"status": CustomerExportJobStatusQueued, "lease_until": 0, "executor": "", "updated_at": now, "progress": string(raw),
	})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrCustomerExportStateConflict
	}
	return nil
}

// RestartConsumptionExport preserves the submission, slot, lease checks and
// original budget. Only the report revisions and the unpublished cursor change.
func RestartConsumptionExport(ctx context.Context, job *CustomerExportJob, selection ConsumptionSelection) error {
	filters, err := job.DecodeFilters()
	if err != nil || filters.Consumption == nil || selection.Actor != job.UserId || filters.Consumption.Filter != selection.Filter {
		return ErrConsumptionScope
	}
	filters.Consumption = &selection
	raw, err := common.Marshal(filters)
	if err != nil {
		return err
	}
	now := common.GetTimestamp()
	q := DB.WithContext(ctx).Model(&CustomerExportJob{}).
		Where("job_id=? AND job_type=? AND executor=? AND status=? AND cancel_requested=? AND lease_until>?", job.JobID, CustomerExportJobTypeConsumption, job.Executor, CustomerExportJobStatusRunning, false, now).
		Updates(map[string]any{"filters": string(raw), "artifact": "", "progress": "", "status": CustomerExportJobStatusQueued, "executor": "", "lease_until": 0, "updated_at": now})
	if q.Error != nil {
		return q.Error
	}
	if q.RowsAffected != 1 {
		return ErrCustomerExportStateConflict
	}
	return nil
}
