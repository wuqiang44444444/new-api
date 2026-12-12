package model

import (
	"context"
	"errors"
	"sort"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

type dailyReportExportReference struct {
	Generation string `gorm:"size:32;primaryKey"`
	JobID      string `gorm:"size:64;primaryKey;index"`
}

func lockBillingExportReport(tx *gorm.DB, filters CustomerExportFilters) (*BillingReportManifest, error) {
	// A locking read sees the current heads under MySQL repeatable read.
	_, report, err := resolveBillingReport(tx.Statement.Context, lockForUpdate(tx), filters.StartTimestamp, filters.EndTimestamp-1, filters.BillingReportVersion, "")
	return report, err
}

// A duplicate submission returns a job without inserting another reference.
// Serialize that decision against publication as well, including regeneration
// from a previous job's frozen filters.
func duplicateCurrentCustomerExport(tx *gorm.DB, filters CustomerExportFilters, jobID string) error {
	if filters.BillingReportVersion != "" {
		if _, err := lockBillingExportReport(tx, filters); err != nil {
			return err
		}
	}
	return errCustomerExportDuplicate(jobID)
}

// Admission and retirement lock the same report rows. The export slot and
// references commit together, so cleanup cannot race an accepted export.
func pinDailyReportExport(tx *gorm.DB, jobID string, filters CustomerExportFilters) error {
	usage := append([]UsageReportDayReference(nil), filters.UsageReportDays...)
	sort.Slice(usage, func(i, j int) bool { return usage[i].Generation < usage[j].Generation })
	var refs []dailyReportExportReference
	for _, ref := range usage {
		var marker usageReportDayRow
		err := lockForUpdate(tx).Where("generation = ? AND user_id = -1 AND payload <> ? AND COALESCE(unavailable_at, 0) = 0", ref.Generation, "").Take(&marker).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return common.NewMessage("Usage report version is unavailable")
		}
		if err != nil {
			return err
		}
		refs = append(refs, dailyReportExportReference{Generation: ref.Generation, JobID: jobID})
	}
	if filters.BillingReportVersion != "" {
		report, err := lockBillingExportReport(tx, filters)
		if err != nil {
			return err
		}
		for _, day := range report.generations {
			refs = append(refs, dailyReportExportReference{Generation: day.ID, JobID: jobID})
		}
	}
	if len(refs) == 0 {
		return nil
	}
	return tx.Create(&refs).Error
}

func activeDailyReportExports(db *gorm.DB) *gorm.DB {
	return db.Table("daily_report_export_references AS ref").
		Joins("JOIN customer_export_jobs AS job ON job.job_id = ref.job_id").
		Where("job.status IN ?", []CustomerExportJobStatus{CustomerExportJobStatusQueued, CustomerExportJobStatusRunning, CustomerExportJobStatusCancelWait})
}

// Job records have their own retention. Release orphan references in bounded
// writes even when the corresponding published generation stays current.
func PruneDailyReportExportReferences(ctx context.Context) error {
	if BillingStatementsPaused() {
		return ErrBillingStatementMaintenanceActive
	}
	db := usageReportMainDB(ctx).WithContext(ctx)
	var refs []dailyReportExportReference
	err := db.Where("NOT EXISTS (SELECT 1 FROM customer_export_jobs job WHERE job.job_id = daily_report_export_references.job_id AND job.status IN ?)", []CustomerExportJobStatus{CustomerExportJobStatusQueued, CustomerExportJobStatusRunning, CustomerExportJobStatusCancelWait}).Limit(dailyReportWriteBatchSize(ctx, 100)).Find(&refs).Error
	if err != nil || len(refs) == 0 {
		return err
	}
	if err := beforeDailyReportWrite(ctx, len(refs)); err != nil {
		return err
	}
	return db.Delete(&refs).Error
}
