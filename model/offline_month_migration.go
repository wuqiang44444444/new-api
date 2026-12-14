package model

import (
	"context"
	"fmt"

	"gorm.io/gorm"
)

// RunOfflineMonthMigration uses the existing per-table transactions. A committed
// first swap survives a failed second swap. Never overwrite a retained copy.
func RunOfflineMonthMigration(ctx context.Context, db *gorm.DB, action string, progress func(string, any)) error {
	if db == nil || db.Dialector.Name() != "postgres" || progress == nil ||
		(action != "inspect" && action != "apply" && action != "verify") {
		return ErrLogMonthGate
	}
	db = db.WithContext(ctx)
	var target struct {
		Supported    bool
		ReadOnly     bool
		OtherClients int64
	}
	if err := db.Raw(`SELECT current_setting('server_version_num')::int >= 120000
 AND current_schema()='public' AND NOT pg_is_in_recovery()
 AND to_regclass('public.logs') IS NOT NULL AND to_regclass('public.billing_report_lines') IS NOT NULL AS supported,
 current_setting('transaction_read_only')::boolean AS read_only,
 (SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND pid<>pg_backend_pid()
 AND backend_type='client backend') AS other_clients`).Scan(&target).Error; err != nil {
		return err
	}
	progress("database", target)
	if !target.Supported {
		return fmt.Errorf("%w: requires PostgreSQL 12+ primary with both public tables", ErrLogMonthGate)
	}
	logs, err := inspectLogMonthSource(db)
	if err != nil {
		return err
	}
	progress("logs.schema", logs)
	lines, err := inspectBillingMonths(db)
	if err != nil {
		return err
	}
	progress("billing_report_lines.schema", lines)
	if action == "apply" && target.ReadOnly {
		return fmt.Errorf("%w: read-only database", ErrLogMonthGate)
	}
	if action == "apply" && target.OtherClients != 0 {
		return fmt.Errorf("%w: stop all database clients including idle pools", ErrLogMonthGate)
	}
	if logs.Candidate || logs.Stages != 0 || logs.Partitioned != logs.Prior || (!logs.Ordinary && !logs.Partitioned) {
		return fmt.Errorf("%w: check logs layout, prior, candidate and stages", ErrLogMonthGate)
	}
	if logs.Ordinary && (!logs.Owner || !logs.Private || !logs.Serial || !logs.ReadyID ||
		logs.Dependencies != 0 || logs.InvalidIndexes != 0 || logs.UnsafeFeatures) {
		return fmt.Errorf("%w: check logs ownership, permissions, sequence, primary key, indexes and dependencies", ErrLogMonthGate)
	}
	if !lines.Safe || lines.Invalid != 0 || lines.Candidate || lines.Stages != 0 ||
		lines.Partitioned != lines.Prior || (!lines.Ordinary && !lines.Partitioned) {
		return fmt.Errorf("%w: check billing layout, references, prior, candidate and stages", ErrBillingMonthGate)
	}
	if logs.Partitioned {
		if ok, err := managedLogParent(db); err != nil {
			return err
		} else if !ok {
			return ErrLogMonthGate
		}
	}
	if lines.Partitioned {
		if ok, err := managedBillingParent(db); err != nil {
			return err
		} else if !ok {
			return ErrBillingMonthGate
		}
	}
	if action == "verify" && (!logs.Partitioned || !lines.Partitioned) {
		return fmt.Errorf("%w: both tables must be partitioned for verification", ErrLogMonthGate)
	}
	logAction := action
	if logs.Partitioned && action == "apply" {
		logAction = "verify"
	}
	progress("logs.start", logAction)
	if err := MaintainLogMonths(ctx, db, logAction, func(phase string, value any) {
		progress("logs."+phase, value)
	}); err != nil {
		return err
	}
	if action == "inspect" {
		return nil
	}
	if lines.Partitioned {
		action = "verify"
	}
	// A long log copy or verification can outlive the original client check.
	// This command always requires downtime, even during a system pause.
	if action == "apply" {
		var busy bool
		if err := db.Raw(`SELECT EXISTS (SELECT FROM pg_stat_activity WHERE datname=current_database()
 AND pid<>pg_backend_pid() AND backend_type='client backend')`).Scan(&busy).Error; err != nil {
			return err
		}
		if busy {
			return fmt.Errorf("%w: another database client connected", ErrBillingMonthGate)
		}
	}
	progress("billing_report_lines.start", action)
	return MaintainBillingMonths(ctx, db, action, func(phase string, value any) {
		progress("billing_report_lines."+phase, value)
	})
}
