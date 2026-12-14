package model

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const statementHandoffReason = "gateway:statement-snapshot-v1"

func statementHandoffRecorded(db *gorm.DB, generation int64) (bool, error) {
	var count int64
	err := db.Session(&gorm.Session{NewDB: true}).Model(&BillingStatementAudit{}).Where("action = ? AND actor_id = ? AND reason = ? AND idempotency_key = ?", "maintenance_end", 0, statementHandoffReason, fmt.Sprintf("statement-handoff:%d", generation)).Count(&count).Error
	return count == 1, err
}

// Keep the observation lineage across the one-time handoff. Administrative
// maintenance always starts a new lineage, even when the reason is the same.
func billingObservationEpoch(db *gorm.DB) (int64, error) {
	var m BillingStatementMaintenance
	if err := db.Session(&gorm.Session{}).First(&m, billingStatementMaintenanceRowID).Error; err != nil {
		return 0, err
	}
	if m.Enabled {
		return comparisonMaintenance(db)
	}
	active, err := statementHandoffRecorded(db, m.Generation)
	if err != nil {
		return 0, err
	}
	if active {
		return m.Generation - 1, nil
	}
	if BillingStatementsPaused() {
		return 0, nil
	}
	return m.Generation, nil
}

func statementLayoutReady(db *gorm.DB) error {
	if !BillingStatementVersionTopologyOK() || statementCallbacksRegistered(DB) || statementCallbacksRegistered(db) {
		return ErrBillingStatementVersionTopology
	}
	if db.Dialector.Name() == "postgres" && os.Getenv("BILLING_MONTH_MIGRATION") == "1" {
		var version int
		if err := db.Raw("SELECT current_setting('server_version_num')::int").Scan(&version).Error; err != nil {
			return err
		}
		if version >= 120000 {
			for _, check := range []func(*gorm.DB) (bool, error){managedLogParent, managedBillingParent} {
				ok, err := check(db)
				if err != nil {
					return err
				}
				if !ok {
					return ErrBillingMonthGate
				}
			}
		}
	}
	return nil
}

func resumeRecordedHandoff(db *gorm.DB, generation int64) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	db = db.WithContext(ctx)
	if err := statementLayoutReady(db); err != nil {
		return err
	}
	var m BillingStatementMaintenance
	if err := db.First(&m, billingStatementMaintenanceRowID).Error; err != nil {
		return err
	}
	ok, err := statementHandoffRecorded(db, generation)
	if err != nil {
		return err
	}
	if !ok || m.Enabled || m.Generation != generation {
		return ErrBillingStatementMaintenanceActive
	}
	// Gateway startup invokes discount initialization before the audited
	// handoff. Complete the idempotent migration only after verifying ownership.
	if common.IsMasterNode && DB.Migrator().HasTable(&ProviderBillingDiscount{}) {
		if err := migrateProviderModelDiscountsToChannel(); err != nil {
			return err
		}
		// A legacy scan can outlive the initial probe. An administrator
		// may have entered a different maintenance generation meanwhile.
		verify, stop := context.WithTimeout(context.Background(), 2*time.Second)
		defer stop()
		var current BillingStatementMaintenance
		if err := db.WithContext(verify).First(&current, billingStatementMaintenanceRowID).Error; err != nil {
			return err
		}
		if current.Enabled || current.Generation != generation {
			return ErrBillingStatementMaintenanceActive
		}
	}
	statementPause.Store(false)
	common.SysLog(fmt.Sprintf("statement snapshot handoff verified: generation=%d log_cleanup=off", generation))
	return nil
}

// Only the leased comparison worker may release a matching system pause.
// A migration failure, unknown owner or parked export keeps publication closed.
func CompleteStatementHandoff(ctx context.Context, task, runner string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	db := usageReportMainDB(ctx).WithContext(ctx)
	if err := statementLayoutReady(db); err != nil {
		return err
	}
	var next int64
	err := db.Transaction(func(tx *gorm.DB) error {
		var lease SystemTaskLock
		if err := lockForUpdate(tx).Where("type = ? AND task_id = ? AND locked_by = ? AND locked_until >= ?", BillingComparisonTaskType, task, runner, common.GetTimestamp()).Take(&lease).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrSystemTaskLockLost
			}
			return err
		}
		m, err := lockBillingStatementMaintenanceTx(ctx, tx)
		if err != nil {
			return err
		}
		if !m.Enabled {
			next = m.Generation
			ok, err := statementHandoffRecorded(tx, next)
			if err != nil {
				return err
			}
			if !ok {
				return ErrBillingStatementMaintenanceActive
			}
			return nil
		}
		gen, err := comparisonMaintenance(tx)
		if err != nil {
			return err
		}
		if gen <= 0 || gen != m.Generation {
			return ErrBillingStatementMaintenanceActive
		}
		parked, err := parkedStatementJobs(tx)
		if err != nil {
			return err
		}
		if parked != 0 {
			return ErrBillingStatementVersionConflict
		}
		next = gen + 1
		now := nowSeconds()
		result := tx.Model(&BillingStatementMaintenance{}).Where("id = ? AND enabled = ? AND generation = ?", m.ID, true, gen).Updates(map[string]any{"enabled": false, "generation": next, "reason": "", "updated_at": now})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrBillingStatementVersionConflict
		}
		return tx.Create(&BillingStatementAudit{Action: "maintenance_end", Reason: statementHandoffReason, IdempotencyKey: fmt.Sprintf("statement-handoff:%d", next), Result: fmt.Sprintf("snapshot-v4 observation_epoch=%d", gen), CreatedAt: now}).Error
	})
	if err != nil {
		return err
	}
	return resumeRecordedHandoff(db, next)
}

func parkedStatementJobs(db *gorm.DB) (int64, error) {
	var parked int64
	err := db.Model(&CustomerExportJob{}).Where("job_type IN ? AND status IN ? AND slot_id = 0", pausedStatementExports, []CustomerExportJobStatus{CustomerExportJobStatusQueued, CustomerExportJobStatusRunning, CustomerExportJobStatusCancelWait}).Count(&parked).Error
	return parked, err
}
