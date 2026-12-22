package model

import (
	"context"
	"database/sql"

	"gorm.io/gorm"
)

// Physical estimates are not ledger counts. Batch row counts describe the
// original published generation, even during incremental retirement.
type MonthStorage struct {
	Relation                                                           string
	OID                                                                int64 `gorm:"column:oid"`
	StatsReset, LiveEstimate, DeadEstimate, Inserted, Updated, Deleted int64
	TableBytes, IndexBytes, ToastBytes, TotalBytes, LastAutoVacuum     int64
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
		return tx.Raw(` SELECT t.relname AS relation,t.relid AS oid,coalesce(extract(epoch from d.stats_reset)::bigint,0) AS stats_reset,
 t.n_live_tup AS live_estimate,t.n_dead_tup AS dead_estimate,t.n_tup_ins AS inserted,t.n_tup_upd AS updated,t.n_tup_del AS deleted,
 pg_table_size(t.relid) AS table_bytes,pg_indexes_size(t.relid) AS index_bytes,
 CASE WHEN c.reltoastrelid<>0 THEN pg_total_relation_size(c.reltoastrelid) ELSE 0 END AS toast_bytes,
 pg_total_relation_size(t.relid) AS total_bytes,coalesce(extract(epoch from t.last_autovacuum)::bigint,0) AS last_auto_vacuum
 FROM pg_stat_user_tables t JOIN pg_class c ON c.oid=t.relid JOIN pg_stat_database d ON d.datname=current_database()
 WHERE t.schemaname='public' AND (t.relname ~ '^logs_month_[0-9]{6}(_sealed(_[0-9]+)?)?$'
 OR t.relname = 'logs_month_fallback') ORDER BY t.relname`).Scan(&rows).Error
	}, &sql.TxOptions{ReadOnly: true})
	return rows, err
}
