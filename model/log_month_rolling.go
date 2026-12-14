package model

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"
)

// Rolling maintenance never replaces an existing relation. A business month
// containing fallback rows must be repaired in a drained maintenance window.
type LogMonthCoverage struct {
	Storage  []MonthStorage `json:",omitempty"`
	Managed  bool
	Missing  []string
	Fallback bool
}

func InspectLogMonthCoverage(ctx context.Context, db *gorm.DB, now time.Time) (LogMonthCoverage, error) {
	var report LogMonthCoverage
	db = db.WithContext(ctx)
	ok, err := managedLogParent(db)
	if err != nil || !ok {
		return report, err
	}
	report.Managed = true
	var parts []struct {
		Name, Bounds string
		Safe         bool
	}
	err = db.Raw(`SELECT c.relname AS name, pg_get_expr(c.relpartbound,c.oid) AS bounds,
    c.relnamespace='public'::regnamespace AND c.relkind='r' AND c.relowner=current_user::regrole
    AND c.relacl IS NULL AND NOT c.relrowsecurity AND (NOT c.relhastriggers OR ` + archiveGuardsSQL + `)
    AND NOT c.relhasrules AND c.relpersistence='p'
    AND (SELECT array_agg(ROW(attname,atttypid,atttypmod) ORDER BY attnum) FROM pg_attribute
      WHERE attrelid=c.oid AND attnum>0 AND NOT attisdropped)
      = (SELECT array_agg(ROW(attname,atttypid,atttypmod) ORDER BY attnum) FROM pg_attribute
      WHERE attrelid=i.inhparent AND attnum>0 AND NOT attisdropped)
    AND (SELECT count(*) FROM pg_index WHERE indrelid=c.oid AND indisvalid AND indisready)
        =(SELECT count(*) FROM pg_index WHERE indrelid='public.logs'::regclass) AS safe
    FROM pg_inherits i JOIN pg_class c ON i.inhrelid=c.oid WHERE i.inhparent='public.logs'::regclass`).Scan(&parts).Error
	if err != nil {
		return report, err
	}
	found := make(map[string]bool)
	for _, part := range parts {
		if !part.Safe {
			return report, errLogPartitionUnsafe
		}
		if part.Name == "logs_month_fallback" && part.Bounds == "DEFAULT" {
			found["default"] = true
			continue
		}
		month, err := time.ParseInLocation("200601", strings.TrimPrefix(part.Name, "logs_month_"), UsageAnalyticsZone())
		if err != nil || part.Name != "logs_month_"+month.Format("200601") || strings.ReplaceAll(part.Bounds, "'", "") != fmt.Sprintf("FOR VALUES FROM (%d) TO (%d)", month.Unix(), month.AddDate(0, 1, 0).Unix()) {
			return report, errLogPartitionUnsafe
		}
		found[month.Format("200601")] = true
	}
	if !found["default"] {
		return report, errLogPartitionUnsafe
	}
	first := time.Unix(naturalMonthStartAt(now.Unix()), 0).In(UsageAnalyticsZone())
	for offset := -3; offset <= 2; offset++ {
		month := first.AddDate(0, offset, 0).Format("200601")
		if !found[month] {
			report.Missing = append(report.Missing, month)
		}
	}
	err = db.Raw("SELECT EXISTS(SELECT FROM public.logs_month_fallback)").Scan(&report.Fallback).Error
	return report, err
}

// Only prebuild empty future months online. The explicit repair command can
// move fallback rows for a missing month, but never reopens an archived month.
func ensureLogMonth(ctx context.Context, db *gorm.DB, now time.Time, key string, offline bool, admit func() bool) error {
	at, err := time.ParseInLocation("200601", key, UsageAnalyticsZone())
	if err != nil || at.Format("200601") != key || db.Dialector.Name() != "postgres" {
		return ErrLogMonthGate
	}
	current := time.Unix(naturalMonthStartAt(now.Unix()), 0).In(UsageAnalyticsZone())
	if at.Before(current.AddDate(0, -3, 0)) || at.After(current.AddDate(0, 2, 0)) || (!offline && !at.After(current)) {
		return ErrLogMonthGate
	}
	from, to := at.Unix(), at.AddDate(0, 1, 0).Unix()
	// key has been parsed and round-tripped and contains only six digits.
	name := "logs_month_" + key
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		timeout := "SET LOCAL statement_timeout='2s'"
		if offline {
			timeout = "SET LOCAL statement_timeout='30min'"
		}
		for _, stmt := range []string{"SET LOCAL search_path=public", "SET LOCAL lock_timeout='20ms'", timeout, "LOCK TABLE ONLY logs IN SHARE UPDATE EXCLUSIVE MODE NOWAIT"} {
			if err := tx.Exec(stmt).Error; err != nil {
				return err
			}
		}
		schema, err := inspectLogMonthSource(tx)
		if err != nil {
			return err
		}
		if !schema.Partitioned || !schema.Owner || !schema.Private || schema.InvalidIndexes != 0 || schema.UnsafeFeatures || !schema.Serial || offline && (schema.OtherClients != 0 || schema.Stages != 0) {
			return ErrLogMonthGate
		}
		coverage, err := InspectLogMonthCoverage(ctx, tx, now)
		if err != nil {
			return err
		}
		if !coverage.Managed {
			return ErrLogMonthGate
		}
		if !slices.Contains(coverage.Missing, key) {
			return nil
		}
		if err := tx.Exec(fmt.Sprintf("CREATE TABLE %s (LIKE logs INCLUDING ALL EXCLUDING IDENTITY, CHECK (created_at >= %d AND created_at < %d))", name, from, to)).Error; err != nil {
			return err
		}
		if offline {
			// Copy in bounded batches before fencing writers. The definitive
			// rescan below also picks up late commits with smaller identities.
			var last int64
			for {
				var ids []int64
				if err := tx.Table("logs_month_fallback").Where("created_at>=? AND created_at<? AND id>?", from, to, last).Order("id").Limit(500).Pluck("id", &ids).Error; err != nil {
					return err
				}
				if len(ids) == 0 {
					break
				}
				upper := ids[len(ids)-1]
				if err := tx.Exec("INSERT INTO "+name+" SELECT * FROM logs_month_fallback WHERE created_at>=? AND created_at<? AND id>? AND id<=?", from, to, last, upper).Error; err != nil {
					return err
				}
				last = upper
			}
			if err := tx.Exec("LOCK TABLE ONLY logs, daily_report_stages IN SHARE MODE NOWAIT").Error; err != nil {
				return err
			}
		}
		if !offline && (admit == nil || !admit()) {
			return ErrDailyReportResourcePressure
		}
		if err := tx.Exec("LOCK TABLE logs_month_fallback IN ACCESS EXCLUSIVE MODE NOWAIT").Error; err != nil {
			return err
		}
		if !offline {
			if err := tx.Exec("SET LOCAL statement_timeout='100ms'").Error; err != nil {
				return err
			}
			var conflict bool
			if err := tx.Raw("SELECT EXISTS (SELECT FROM logs_month_fallback WHERE created_at>=? AND created_at<?)", from, to).Scan(&conflict).Error; err != nil {
				return err
			}
			if conflict {
				return ErrLogMonthGate
			}
		}
		if offline {
			var inProgress bool
			if err := tx.Raw("SELECT EXISTS(SELECT FROM daily_report_stages)").Scan(&inProgress).Error; err != nil {
				return err
			}
			if inProgress {
				return ErrLogMonthGate
			}
			if err := tx.Exec("INSERT INTO "+name+" SELECT * FROM logs_month_fallback WHERE created_at>=? AND created_at<? ON CONFLICT (id,created_at) DO NOTHING", from, to).Error; err != nil {
				return err
			}
			var changed bool
			if err := tx.Raw("SELECT EXISTS(SELECT FROM (SELECT * FROM logs_month_fallback WHERE created_at>=? AND created_at<?) a FULL JOIN "+name+" b USING(id,created_at) WHERE a.id IS NULL OR b.id IS NULL OR ROW(a.*) IS DISTINCT FROM ROW(b.*))", from, to).Scan(&changed).Error; err != nil {
				return err
			}
			if changed {
				return ErrLogMonthGate
			}
			if err := tx.Exec("DELETE FROM logs_month_fallback WHERE created_at>=? AND created_at<?", from, to).Error; err != nil {
				return err
			}
		}
		return tx.Exec(fmt.Sprintf("ALTER TABLE logs ATTACH PARTITION %s FOR VALUES FROM (%d) TO (%d)", name, from, to)).Error
	})
}

func PrebuildLogMonths(ctx context.Context, now time.Time, admit func() bool) (LogMonthCoverage, error) {
	db := usageReportLogDB(ctx)
	report, err := InspectLogMonthCoverage(ctx, db, now)
	if err != nil || !report.Managed {
		return report, err
	}
	current := now.In(UsageAnalyticsZone()).Format("200601")
	for _, key := range report.Missing {
		if key <= current {
			continue
		}
		if admit == nil || !admit() {
			return report, ErrDailyReportResourcePressure
		}
		err := executeObservedDailyReportBatch(ctx, 2*time.Second, func(batch context.Context) error { return ensureLogMonth(batch, db, now, key, false, admit) })
		if err != nil {
			return report, err
		}
	}
	if len(report.Missing) > 0 {
		report, err = InspectLogMonthCoverage(ctx, db, now)
	}
	if err == nil && (report.Fallback || len(report.Missing) > 0) {
		err = ErrLogMonthGate
	}
	return report, err
}
