package model

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// The gateway starts closed until the durable handoff is verified.
var statementPause atomic.Bool

func BillingStatementsPaused() bool { return statementPause.Load() }

// PauseBillingStatements is called before the Gateway initializes databases,
// runs jobs or serves requests. Never gate funding or task delivery on it.
func PauseBillingStatements() {
	statementPause.Store(true)
}

var errStatementPauseOtherOwner = errors.New("another maintenance operation is active")

const statementPauseReason = "gateway:statement-pause-v1"

// Persist the recovery boundary off the request/startup path. A failed audit
// never turns tracking back on or allows publication. Actor 0 denotes system.
func recordStatementPause(ctx context.Context, db *gorm.DB, started int64) (int64, error) {
	var m BillingStatementMaintenance
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockForUpdate(tx).First(&m, billingStatementMaintenanceRowID).Error; err != nil {
			return err
		}
		if m.Enabled {
			if m.Reason != statementPauseReason {
				return errStatementPauseOtherOwner
			}
			// A matching reason alone cannot establish system ownership.
			var audit BillingStatementAudit
			return tx.Where("idempotency_key = ? AND action = ? AND actor_id = ? AND reason = ?",
				fmt.Sprintf("statement-pause:%d", m.Generation), "maintenance_begin", 0, statementPauseReason).First(&audit).Error
		}
		if active, err := statementHandoffRecorded(tx, m.Generation); err != nil || active {
			return err
		}
		var earlier BillingStatementAudit
		if err := tx.Where("action = ? AND actor_id = ? AND reason = ?", "maintenance_begin", 0, statementPauseReason).
			Order("id ASC").Limit(1).Find(&earlier).Error; err != nil {
			return err
		}
		if earlier.ID != 0 {
			started = min(started, earlier.CreatedAt)
			common.SysError(fmt.Sprintf("statement pause maintenance unexpectedly closed; review from started_at=%d", started))
		}
		now := nowSeconds()
		result := tx.Model(&BillingStatementMaintenance{}).
			Where("id = ? AND enabled = ? AND generation = ?", m.ID, false, m.Generation).
			Updates(map[string]any{"enabled": true, "generation": m.Generation + 1, "reason": statementPauseReason, "updated_at": now})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrBillingStatementVersionConflict
		}
		m.Generation++
		return tx.Create(&BillingStatementAudit{
			Action: "maintenance_begin", IdempotencyKey: fmt.Sprintf("statement-pause:%d", m.Generation),
			Reason: statementPauseReason, Result: fmt.Sprintf("generation=%d started_at=%d version=%s", m.Generation, started, common.Version),
			CreatedAt: started,
		}).Error
	})
	return m.Generation, err
}

func StartStatementPauseAudit(started int64) {
	if !BillingStatementsPaused() {
		return
	}
	startStatementFailureWorker(DB)
	registered := statementCallbacksRegistered(DB) || (LOG_DB != DB && statementCallbacksRegistered(LOG_DB))
	if registered {
		common.SysError("statement pause: unexpected source callbacks registered, verify gateway deployment")
	}
	common.SysLog(fmt.Sprintf("statement pause active: started_at=%d source_callbacks_registered=%t publication=off log_cleanup=off", started, registered))
	go persistStatementPause(DB, started)
}

func statementCallbacksRegistered(db *gorm.DB) bool {
	return db != nil && (db.Callback().Create().Get("billing_statement:created") != nil ||
		db.Callback().Update().Get("billing_statement:before_update") != nil ||
		db.Callback().Update().Get("billing_statement:updated") != nil ||
		db.Callback().Delete().Get("billing_statement:before_delete") != nil ||
		db.Callback().Delete().Get("billing_statement:deleted") != nil)
}

func persistStatementPause(db *gorm.DB, started int64) {
	for _, delay := range []time.Duration{0, 2 * time.Second, 10 * time.Second} {
		if delay > 0 {
			time.Sleep(delay)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		generation, err := recordStatementPause(ctx, db, started)
		cancel()
		if err == nil {
			if err := resumeRecordedHandoff(db, generation); err == nil && !BillingStatementsPaused() {
				return
			}
			common.SysLog(fmt.Sprintf("statement pause active: maintenance_generation=%d", generation))
			return
		}
		cause := "storage"
		switch {
		case errors.Is(err, errStatementPauseOtherOwner):
			cause = "other_owner"
		case errors.Is(err, gorm.ErrRecordNotFound):
			cause = "missing_control_or_audit"
		case errors.Is(err, context.DeadlineExceeded):
			cause = "timeout"
		case errors.Is(err, ErrBillingStatementVersionConflict):
			cause = "generation_conflict"
		}
		common.SysError(fmt.Sprintf("statement pause audit unavailable: started_at=%d cause=%s; local protections remain active, unsafe rollback prohibited", started, cause))
	}
}

// Source retention is still authoritative when writers no longer maintain
// revisions. Preserve the former behavior of unrelated, untracked databases.
func billingRetentionReadable() bool {
	return DB != nil && BillingStatementVersionTopologyOK() && DB.Migrator().HasTable(&BillingStatementRetention{})
}

func StatementTaskPaused(kind string) bool {
	return kind == SystemTaskTypeLogCleanup || BillingStatementsPaused() && (kind == UsageReportTaskType || kind == SystemTaskTypeUsageReportMail)
}

var pausedStatementExports = []string{
	CustomerExportJobTypeStatementVersion, CustomerExportJobTypeStatementDetails,
	CustomerExportJobTypeStatementArchive, CustomerExportJobTypeStatementSummary,
	CustomerExportJobTypeCustomerStatements, CustomerExportJobTypeUpstreamDetails,
	CustomerExportJobTypeUpstreamSummary,
}

func StatementExportPaused(kind string) bool {
	return BillingStatementsPaused() && slices.Contains(pausedStatementExports, kind)
}

// Filter before LIMIT and queue timeouts. Otherwise old, frozen jobs can
// starve unrelated usage exports or be marked failed during a restart.
func runnableCustomerExports(db *gorm.DB) *gorm.DB {
	if BillingStatementsPaused() {
		return db.Where("job_type NOT IN ?", pausedStatementExports)
	}
	return db
}

// A stopped job may still own one of the three global slots and its user's
// unique active key. Release only those reservations, in the same transaction
// as admission of a runnable export. Preserve job, lease, checkpoints and files.
// Recovery must revalidate and re-admit these jobs before resuming the queue.
func parkStatementExports(tx *gorm.DB) error {
	var slots []CustomerExportSlot
	if err := tx.Where("job_id <> ?", "").Order("id").Limit(CustomerExportSlotCount).Find(&slots).Error; err != nil {
		return err
	}
	for _, slot := range slots {
		result := tx.Model(&CustomerExportJob{}).
			Where("job_id = ? AND slot_id = ? AND job_type IN ?", slot.JobID, slot.ID, pausedStatementExports).
			Where("status IN ?", []CustomerExportJobStatus{CustomerExportJobStatusQueued, CustomerExportJobStatusRunning, CustomerExportJobStatusCancelWait}).
			UpdateColumns(map[string]any{"slot_id": 0, "active_key": nil})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 1 {
			if err := freeCustomerExportSlot(tx, slot.JobID); err != nil {
				return err
			}
		}
	}
	return nil
}
