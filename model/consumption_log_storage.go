package model

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// This is storage preparation, never a report worker operation. Serialize
// against other starters in the actual log database, including split layouts.
func prepareConsumptionLogs(ctx context.Context, db *gorm.DB, now time.Time, fresh bool) error {
	db = db.WithContext(ctx)
	partitioned, err := consumptionPartitioned(db)
	if err != nil {
		return err
	}
	if !partitioned {
		if !db.Migrator().HasTable(&Log{}) {
			if !fresh {
				return errLogPartitionUnsafe
			}
			if err := db.Migrator().CreateTable(&Log{}); err != nil {
				return err
			}
		}
		return prepareConsumptionLogShape(db)
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext('logs.month.startup'))").Error; err != nil {
			return err
		}
		var safe bool
		if err := tx.Raw("SELECT current_schema()='public' AND current_setting('server_version_num')::int>=120000 AND to_regclass('logs') IS NOT DISTINCT FROM to_regclass('public.logs')").Scan(&safe).Error; err != nil {
			return err
		}
		if !safe {
			return errLogPartitionUnsafe
		}
		if err := tx.Exec("SET LOCAL search_path=public").Error; err != nil {
			return err
		}
		if err := checkLogArchiveCatalog(tx, MonthArchivePath()); err != nil {
			return err
		}
		if !tx.Migrator().HasTable(&Log{}) {
			if !fresh || tx.Migrator().HasTable("logs_prior") || tx.Migrator().HasTable("logs_month_fallback") {
				return errLogPartitionUnsafe
			}
			if err := tx.Migrator().CreateTable(&Log{}); err != nil {
				return err
			}
		}
		if err := prepareConsumptionLogShape(tx); err != nil {
			return err
		}
		schema, err := inspectActiveLogLayout(tx)
		if err != nil {
			return err
		}
		if !schema.Owner || !schema.Private || !schema.Serial || schema.UnsafeFeatures || schema.Candidate || schema.InvalidIndexes != 0 {
			return errLogPartitionUnsafe
		}
		if schema.Ordinary {
			if !schema.ReadyID || schema.Dependencies != 0 || tx.Migrator().HasTable("logs_prior") {
				return errLogPartitionUnsafe
			}
			if err := partitionConsumptionLogs(ctx, tx, schema.Indexes); err != nil {
				return err
			}
		}
		report, err := InspectLogMonthCoverage(ctx, tx, now)
		if err != nil {
			return err
		}
		if !report.Managed || report.discontinuous || report.Fallback {
			return errLogPartitionUnsafe
		}
		for _, month := range report.Missing {
			if err := ensureLogMonth(ctx, tx, now, month, func() bool { return ctx.Err() == nil }); err != nil {
				return err
			}
		}
		if len(report.Missing) > 0 {
			report, err = InspectLogMonthCoverage(ctx, tx, now)
			if err != nil {
				return err
			}
			if !report.Managed || report.discontinuous || report.Fallback || len(report.Missing) > 0 {
				return errLogPartitionUnsafe
			}
		}
		if err := prepareConsumptionLogShape(tx); err != nil {
			return err
		}
		// A non-transactional sequence may advance during the check. Read the
		// indexed upper bound first. Never move an active sequence on restart.
		var high int64
		if err := tx.Raw("SELECT coalesce((SELECT id FROM logs ORDER BY id DESC LIMIT 1),0)").Scan(&high).Error; err != nil {
			return err
		}
		var ok bool
		if err := tx.Raw(`SELECT seqincrement=1 AND NOT seqcycle AND seqcache=1 AND last_value < seqmax
   AND (last_value > ? OR (last_value=? AND is_called))
   FROM pg_sequence,logs_month_candidate_id_seq WHERE seqrelid=pg_get_serial_sequence('logs','id')::regclass
   AND seqrelid='logs_month_candidate_id_seq'::regclass`, high, high).Scan(&ok).Error; err != nil {
			return err
		}
		if !ok {
			return errLogPartitionUnsafe
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
}

func prepareConsumptionLogShape(db *gorm.DB) error {
	for name, cols := range map[string][]string{"idx_created_at_id": {"created_at", "id"}, "idx_user_id_id": {"user_id", "id"}, "idx_logs_request_id": {"request_id"}} {
		index, err := inspectManagedIndex(db, &Log{}, name)
		if err != nil {
			return err
		}
		if index == nil || index.unique || !index.plain || !slices.Equal(index.columns, cols) {
			return errLogPartitionUnsafe
		}
	}
	stmt := &gorm.Statement{DB: db}
	if err := stmt.Parse(&Log{}); err != nil {
		return err
	}
	rows, err := db.Model(&Log{}).Limit(0).Rows()
	if err != nil {
		return err
	}
	columns, err := rows.Columns()
	rows.Close()
	if err != nil {
		return err
	}
	// A model default cannot reconstruct evidence in an existing log.
	for _, field := range stmt.Schema.Fields {
		if field.Creatable && field.DBName != "" && !slices.Contains(columns, field.DBName) {
			return fmt.Errorf("%w: logs.%s missing", errLogPartitionUnsafe, field.DBName)
		}
	}
	return nil
}

// The gateway serves nothing until this returns, so reuse the offline
// migration: SHARE blocks writes for the whole copy and the original stays
// as logs_prior. A failure rolls everything back and stops startup.
func partitionConsumptionLogs(ctx context.Context, tx *gorm.DB, indexCount int64) error {
	if err := tx.Exec("LOCK TABLE logs IN SHARE MODE NOWAIT").Error; err != nil {
		return err
	}
	progress := func(phase string, value any) {
		common.SysLog(fmt.Sprintf("logs partition migration: %s %v", phase, value))
	}
	r, err := inventoryLogMonths(tx)
	progress("inventory", r)
	if err != nil {
		return err
	}
	return buildOfflineLogMonths(ctx, tx, r, indexCount, progress, false)
}
