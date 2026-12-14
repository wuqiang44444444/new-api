package model

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

var ErrBillingMonthGate = errors.New("billing month migration requires review")

type billingMonthInventory struct {
	Version, Generations, Heads, References, Guards, Stages, Invalid, OtherClients int64
	Ordinary, Partitioned, Prior, Candidate, Safe, HasKey                          bool
}

func inspectBillingMonths(db *gorm.DB) (billingMonthInventory, error) {
	var m billingMonthInventory
	if err := db.Raw("SELECT current_setting('server_version_num')::int").Scan(&m.Version).Error; err != nil {
		return m, err
	}
	if m.Version < 120000 {
		return m, ErrBillingMonthGate
	}
	err := db.Raw(`SELECT current_setting('server_version_num')::int AS version, relkind='r' AS ordinary, relkind='p' AS partitioned,
 to_regclass('public.billing_report_lines_prior') IS NOT NULL AS prior,
 to_regclass('public.billing_report_lines_candidate') IS NOT NULL AS candidate,
 EXISTS(SELECT FROM pg_attribute WHERE attrelid=c.oid AND attname='month_start' AND NOT attisdropped) AS has_key,
 relowner=current_user::regrole AND relacl IS NULL AND NOT relrowsecurity AND NOT relforcerowsecurity
 AND NOT relispartition AND NOT relhasrules AND relpersistence='p' AND relreplident='d'
 AND NOT EXISTS(SELECT FROM pg_trigger WHERE tgrelid=c.oid AND NOT tgisinternal AND NOT (tgname='billing_copy_dirty' AND tgfoid=to_regprocedure('public.billing_copy_dirty()') AND tgenabled='O'))
 AND NOT EXISTS(SELECT FROM pg_publication_rel WHERE prrelid=c.oid)
 AND NOT EXISTS(SELECT FROM pg_attribute WHERE attrelid=c.oid AND (attacl IS NOT NULL OR attgenerated<>'' OR attidentity<>''))
 AND NOT EXISTS(SELECT FROM pg_depend WHERE refclassid='pg_class'::regclass AND refobjid=c.oid AND deptype='n')
 AND NOT EXISTS(SELECT FROM pg_index WHERE indrelid=c.oid AND (NOT indisvalid OR NOT indisready OR (indisunique AND NOT indisprimary) OR indexprs IS NOT NULL OR indpred IS NOT NULL))
 AND (SELECT count(*) FROM pg_index WHERE indrelid=c.oid)=4
 AND (relkind='p' OR (EXISTS (SELECT FROM pg_constraint WHERE conrelid=c.oid AND pg_get_constraintdef(oid)='PRIMARY KEY (generation, source_id)')
 AND NOT EXISTS(SELECT FROM pg_constraint WHERE conrelid=c.oid AND contype NOT IN ('p','n')))) AS safe,
 (SELECT count(*) FROM billing_report_generations) AS generations,
 (SELECT count(*) FROM billing_report_heads) AS heads,
 (SELECT count(*) FROM daily_report_export_references) AS "references",
 (SELECT count(*) FROM billing_review_guards) AS guards,
 (SELECT count(*) FROM daily_report_stages) AS stages,
 (SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND pid<>pg_backend_pid() AND backend_type='client backend' AND application_name NOT IN ('log_month_observer','billing_month_observer')) AS other_clients,
 (SELECT count(*) FROM billing_report_heads h LEFT JOIN billing_report_generations g ON h.generation=g.id WHERE g.id IS NULL OR h.start IS DISTINCT FROM g.start OR g.published IS NOT TRUE)
 + (SELECT count(*) FROM billing_review_guards r LEFT JOIN billing_report_generations g ON r.reviewed_generation=g.id WHERE g.id IS NULL OR r.start IS DISTINCT FROM g.start)
 + (SELECT count(*) FROM daily_report_export_references r LEFT JOIN billing_report_generations g ON r.generation=g.id
   WHERE g.id IS NULL AND NOT EXISTS(SELECT FROM usage_report_day_rows u WHERE u.generation=r.generation AND u.user_id=-1 AND u.payload<>''))
 + (SELECT count(*) FROM billing_report_generations WHERE start IS NULL OR start<=0 OR (start+28800)%86400<>0 OR id='') AS invalid
 FROM pg_class c WHERE c.oid='public.billing_report_lines'::regclass`).Scan(&m).Error
	return m, err
}

func managedBillingParent(db *gorm.DB) (bool, error) {
	var parent bool
	if err := db.Raw("SELECT EXISTS(SELECT FROM pg_class WHERE oid=to_regclass('billing_report_lines') AND relkind='p')").Scan(&parent).Error; err != nil || !parent {
		return false, err
	}
	var valid bool
	if err := db.Raw(`SELECT current_setting('server_version_num')::int>=120000 AND pg_get_partkeydef(partrelid)='RANGE (month_start)' AND partdefid=0
 AND EXISTS(SELECT FROM pg_constraint WHERE conrelid=partrelid AND pg_get_constraintdef(oid)='PRIMARY KEY (generation, source_id, month_start)')
 AND EXISTS(SELECT FROM pg_constraint WHERE conrelid=partrelid AND convalidated AND conname='billing_lines_generation_month' AND confrelid='public.billing_report_generations'::regclass AND pg_get_constraintdef(oid)='FOREIGN KEY (generation, month_start) REFERENCES billing_report_generations(id, month_start)')
 AND EXISTS(SELECT FROM pg_constraint WHERE conrelid='public.billing_report_generations'::regclass AND conname='billing_month_date' AND contype='c' AND convalidated)
 AND EXISTS(SELECT FROM pg_attribute WHERE attrelid='public.billing_report_generations'::regclass AND attname='month_start' AND attnotnull)
 AND EXISTS(SELECT FROM pg_trigger WHERE tgrelid='public.billing_report_generations'::regclass AND tgname='billing_month_immutable' AND tgenabled='O')
 AND (SELECT count(*) FROM pg_index WHERE indrelid=partrelid AND indisready AND indisvalid)=4
 FROM pg_partitioned_table WHERE partrelid='public.billing_report_lines'::regclass`).Scan(&valid).Error; err != nil {
		return false, err
	}
	if !valid {
		return false, ErrBillingMonthGate
	}
	stmt := &gorm.Statement{DB: db}
	if err := stmt.Parse(&billingReportLine{}); err != nil {
		return false, err
	}
	var found int64
	if err := db.Raw("SELECT count(*) FROM pg_attribute WHERE attrelid='public.billing_report_lines'::regclass AND attnum>0 AND NOT attisdropped AND attname IN ?", stmt.Schema.DBNames).Scan(&found).Error; err != nil {
		return false, err
	}
	if found != int64(len(stmt.Schema.DBNames)) {
		return false, ErrBillingMonthGate
	}
	return true, nil
}

// EnsureBillingMonths runs inside the comparison task, never on an API
// request. Ordinary log stores keep their existing compatibility layout.
func EnsureBillingMonths(ctx context.Context, taskID, runnerID string, progress func(string, any)) error {
	db := usageReportMainDB(ctx)
	if db != usageReportLogDB(ctx) || db.Dialector.Name() != "postgres" {
		return nil
	}
	db = db.WithContext(ctx)
	if managed, err := managedBillingParent(db); err != nil || managed {
		return err
	}
	if managed, err := managedLogParent(db); err != nil {
		return err
	} else if !managed {
		// A requested online conversion requires the verified logging layout.
		var version int
		if err := db.Raw("SELECT current_setting('server_version_num')::int").Scan(&version).Error; err != nil {
			return err
		}
		if version < 120000 {
			return nil
		}
		return ErrBillingMonthGate
	}
	var reverted bool
	if err := db.Raw("SELECT EXISTS(SELECT FROM pg_namespace WHERE nspname ~ '^billing_retained_[0-9]+$')").Scan(&reverted).Error; err != nil || reverted {
		return err
	}
	generation, err := comparisonMaintenance(db)
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && generation <= 0) {
		return ErrDailyReportResourcePressure
	}
	if err != nil {
		return err
	}
	fence := func(tx *gorm.DB) error {
		var lease SystemTaskLock
		if err := tx.Session(&gorm.Session{}).Where("type = ? AND task_id = ? AND locked_by = ? AND locked_until >= ?", BillingComparisonTaskType, taskID, runnerID, common.GetTimestamp()).Take(&lease).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrSystemTaskLockLost
			}
			return err
		}
		current, err := comparisonMaintenance(tx)
		if err != nil {
			return err
		}
		if current != generation || !BillingStatementsPaused() {
			return ErrBillingStatementMaintenanceActive
		}
		return nil
	}
	if err := fence(db); err != nil {
		return err
	}
	return resumeBillingCopy(ctx, db, progress, fence)
}

func MaintainBillingMonths(ctx context.Context, db *gorm.DB, action string, progress func(string, any)) error {
	if db == nil || db.Dialector.Name() != "postgres" || progress == nil {
		return ErrBillingMonthGate
	}
	db = db.WithContext(ctx)
	m, err := inspectBillingMonths(db)
	if err != nil {
		return err
	}
	progress("inventory", m)
	if action == "inspect" {
		return nil
	}
	if !m.Safe || m.Invalid != 0 || m.Stages != 0 || m.Candidate {
		return ErrBillingMonthGate
	}
	if action != "verify" && m.OtherClients > 0 {
		generation, err := comparisonMaintenance(db)
		if err != nil {
			return err
		}
		if generation <= 0 {
			return ErrBillingMonthGate
		}
	}
	return maintainBillingLayout(ctx, db, action, m, progress)
}

// Never create a partition during a customer request or a comparison.
// Repair gaps in the online window only. Never reopen archived days.
func PrebuildBillingMonths(ctx context.Context, now time.Time, admit func() bool) error {
	db := usageReportMainDB(ctx).WithContext(ctx)
	if db.Dialector.Name() != "postgres" {
		return nil
	}
	managed, err := managedBillingParent(db)
	if err != nil || !managed {
		return err
	}
	first := time.Unix(naturalMonthStartAt(now.Unix()), 0).In(UsageAnalyticsZone())
	for n := -3; n <= 2; n++ {
		month := first.AddDate(0, n, 0)
		var exists bool
		err := db.Raw(`SELECT EXISTS(SELECT FROM pg_inherits i JOIN pg_class c ON c.oid=i.inhrelid WHERE i.inhparent='public.billing_report_lines'::regclass AND c.relnamespace='public'::regnamespace AND c.relname=? AND replace(pg_get_expr(c.relpartbound,c.oid),'''','')=?)`,
			"billing_lines_"+month.Format("200601"), fmt.Sprintf("FOR VALUES FROM (%d) TO (%d)", month.Unix(), month.AddDate(0, 1, 0).Unix())).Scan(&exists).Error
		if err != nil {
			return err
		}
		if exists {
			continue
		}
		if n <= 0 {
			// A missing partition with published rows is data loss, not an empty month.
			var populated bool
			if err := db.Raw("SELECT EXISTS(SELECT FROM billing_report_generations WHERE start>=? AND start<? AND rows>0)", month.Unix(), month.AddDate(0, 1, 0).Unix()).Scan(&populated).Error; err != nil {
				return err
			}
			if populated {
				return ErrBillingMonthGate
			}
		}
		if admit == nil || !admit() {
			return ErrDailyReportResourcePressure
		}
		err = executeObservedDailyReportBatch(ctx, 2*time.Second, func(batch context.Context) error {
			return db.WithContext(batch).Transaction(func(tx *gorm.DB) error {
				for _, stmt := range []string{"SET LOCAL search_path=public", "SET LOCAL lock_timeout='20ms'", "SET LOCAL statement_timeout='100ms'", "LOCK TABLE ONLY billing_report_lines IN ACCESS EXCLUSIVE MODE NOWAIT"} {
					if err := tx.Exec(stmt).Error; err != nil {
						return err
					}
				}
				if !admit() {
					return ErrDailyReportResourcePressure
				}
				return createBillingMonth(tx, "billing_report_lines", month.Unix())
			})
		})
		if err != nil {
			return err
		}
	}
	return nil
}
