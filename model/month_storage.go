package model

import (
	"context"
	"database/sql"

	"gorm.io/gorm"
)

// Physical estimates are not ledger counts. Batch row counts describe the
// original published generation, even during incremental retirement.
type MonthStorage struct {
	Relation                                                                                           string
	OID                                                                                                int64 `gorm:"column:oid"`
	StatsReset, LiveEstimate, DeadEstimate, Inserted, Updated, Deleted                                 int64
	TableBytes, IndexBytes, ToastBytes, TotalBytes, LastAutoVacuum                                     int64
	CurrentBatches, CurrentRows, OldBatches, OldOriginalRows, ReviewProtectedOldRows, OldestRetirement int64
}

// InspectMonthStorage reads metadata only, never the contents of a leaf.
// Compare counters only across samples with the same OID and reset epoch.
func InspectMonthStorage(ctx context.Context, db *gorm.DB) ([]MonthStorage, error) {
	if db == nil {
		db = usageReportMainDB(ctx)
	}
	if db.Dialector.Name() != "postgres" {
		return nil, nil
	}
	var rows []MonthStorage
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var billing bool
		if err := tx.Raw(`SELECT to_regclass('public.billing_report_heads') IS NOT NULL
 AND to_regclass('public.billing_review_guards') IS NOT NULL AND to_regclass('public.billing_report_generations') IS NOT NULL`).Scan(&billing).Error; err != nil {
			return err
		}
		batches := "SELECT NULL::text AS relation,0 AS current_batches,0 AS current_rows,0 AS old_batches,0 AS old_original_rows,0 AS review_protected_old_rows,0 AS oldest_retirement WHERE false"
		if billing {
			batches = `SELECT 'billing_lines_'||to_char(to_timestamp(g.start) AT TIME ZONE 'Asia/Shanghai','YYYYMM') AS relation,
 count(h.generation) AS current_batches,sum(g.rows) FILTER (WHERE h.generation IS NOT NULL) AS current_rows,
 count(*) FILTER (WHERE h.generation IS NULL AND g.retired_at>0) AS old_batches,
 sum(g.rows) FILTER (WHERE h.generation IS NULL AND g.retired_at>0) AS old_original_rows,
 sum(g.rows) FILTER (WHERE h.generation IS NULL AND r.reviewed_generation IS NOT NULL) AS review_protected_old_rows,
 min(g.retired_at) FILTER (WHERE h.generation IS NULL AND g.retired_at>0) AS oldest_retirement
 FROM public.billing_report_generations g LEFT JOIN public.billing_report_heads h ON h.generation=g.id AND h.start=g.start
 LEFT JOIN (SELECT DISTINCT reviewed_generation FROM public.billing_review_guards) r ON r.reviewed_generation=g.id GROUP BY 1`
		}
		return tx.Raw(`WITH batches AS (` + batches + `)
 SELECT t.relname AS relation,t.relid AS oid,coalesce(extract(epoch from d.stats_reset)::bigint,0) AS stats_reset,
 t.n_live_tup AS live_estimate,t.n_dead_tup AS dead_estimate,t.n_tup_ins AS inserted,t.n_tup_upd AS updated,t.n_tup_del AS deleted,
 pg_table_size(t.relid) AS table_bytes,pg_indexes_size(t.relid) AS index_bytes,
 CASE WHEN c.reltoastrelid<>0 THEN pg_total_relation_size(c.reltoastrelid) ELSE 0 END AS toast_bytes,
 pg_total_relation_size(t.relid) AS total_bytes,coalesce(extract(epoch from t.last_autovacuum)::bigint,0) AS last_auto_vacuum,
 b.current_batches,b.current_rows,b.old_batches,b.old_original_rows,b.review_protected_old_rows,b.oldest_retirement
 FROM pg_stat_user_tables t JOIN pg_class c ON c.oid=t.relid JOIN pg_stat_database d ON d.datname=current_database()
 LEFT JOIN batches b ON b.relation=t.relname
 WHERE t.schemaname='public' AND (t.relname ~ '^(logs_month|billing_lines)_[0-9]{6}(_sealed)?$'
 OR t.relname IN ('logs_month_fallback','logs_prior','billing_report_lines_prior')) ORDER BY t.relname`).Scan(&rows).Error
	}, &sql.TxOptions{ReadOnly: true})
	return rows, err
}
