package main

import (
	"context"
	"database/sql"
	"github.com/QuantumNous/new-api/model"

	"gorm.io/gorm"
)

// Scan counters are cumulative. Readers are transactions holding a shared
// relation lock, which alone does not establish that rows were scanned.
type relationRead struct {
	Storage                                                                    *model.MonthStorage `gorm:"-"`
	Relation                                                                   string
	Sequential, Indexed, Inserted, Updated, Deleted, Readers, Bounded, Billing int64
}

func inspectLogReads(ctx context.Context, db *gorm.DB) ([]relationRead, error) {
	var out []relationRead
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return tx.Raw(`WITH sessions AS (
 SELECT a.pid, a.query ~* 'from[[:space:]]+"?logs"?[[:space:]]' AND a.query ~* 'created_at[[:space:]"]*[<>]' AS bounded,
 EXISTS(SELECT FROM pg_locks x WHERE x.pid=a.pid AND x.granted AND x.relation=to_regclass('billing_report_lines')) AS billing
 FROM pg_stat_activity a WHERE a.datname=current_database() AND a.pid<>pg_backend_pid() AND a.xact_start IS NOT NULL
 ), readers AS (
 SELECT l.relation,count(distinct l.pid) AS readers,count(distinct l.pid) FILTER(WHERE s.bounded) AS bounded,
 count(distinct l.pid) FILTER(WHERE s.billing) AS billing
 FROM pg_locks l JOIN sessions s USING(pid)
 WHERE l.mode='AccessShareLock' AND l.granted AND l.locktype='relation' GROUP BY l.relation
 )
 SELECT t.relname AS relation,t.seq_scan AS sequential,coalesce(t.idx_scan,0) AS indexed,t.n_tup_ins AS inserted,
 t.n_tup_upd AS updated,t.n_tup_del AS deleted,coalesce(r.readers,0) AS readers,coalesce(r.bounded,0) AS bounded,coalesce(r.billing,0) AS billing
 FROM pg_stat_all_tables t LEFT JOIN readers r ON r.relation=t.relid
 WHERE t.schemaname='public' AND (t.relname IN ('logs','logs_prior','logs_month_fallback','billing_report_lines','billing_report_lines_prior') OR t.relname ~ '^(logs_month|billing_lines)_[0-9]{6}(_sealed)?$') ORDER BY t.relname`).Scan(&out).Error
	}, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	storage, err := model.InspectMonthStorage(ctx, db)
	if err != nil {
		return nil, err
	}
	byName := map[string]*model.MonthStorage{}
	for i := range storage {
		byName[storage[i].Relation] = &storage[i]
	}
	for i := range out {
		out[i].Storage = byName[out[i].Relation]
	}
	return out, nil
}
