package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"gorm.io/gorm"
)

var ErrLogMonthGate = errors.New("offline log migration rejected")

type logMonthSource struct {
	Version, Indexes, Stages, Dependencies, OtherClients, InvalidIndexes                     int64
	Ordinary, Partitioned, Owner, Private, Serial, ReadyID, Prior, Candidate, UnsafeFeatures bool
}
type logMonthRange struct {
	Rows, FirstAt, LastAt, MinID, MaxID, Invalid int64
}
type logMonthProgress func(string, any)

func inspectLogMonthSource(tx *gorm.DB) (logMonthSource, error) {
	s, err := inspectActiveLogLayout(tx)
	if err != nil {
		return s, err
	}
	err = tx.Raw(`SELECT to_regclass('logs_prior') IS NOT NULL`).Row().Scan(&s.Prior)
	if err == nil && tx.Migrator().HasTable("daily_report_stages") {
		err = tx.Table("daily_report_stages").Count(&s.Stages).Error
	}
	return s, err
}

func inspectActiveLogLayout(tx *gorm.DB) (logMonthSource, error) {
	var s logMonthSource
	err := tx.Raw(`SELECT current_setting('server_version_num')::int AS version,
 relkind='r' AS ordinary,relkind='p' AS partitioned, relowner=current_user::regrole AS owner,
 relacl IS NULL AND NOT EXISTS (SELECT FROM pg_attribute WHERE attrelid=c.oid AND attacl IS NOT NULL) AS private,
 pg_get_serial_sequence('logs','id')=CASE WHEN relkind='r' THEN 'public.logs_id_seq' ELSE 'public.logs_month_candidate_id_seq' END AS serial,
 EXISTS (SELECT FROM pg_constraint WHERE conrelid=c.oid AND contype='p' AND pg_get_constraintdef(oid)='PRIMARY KEY (id)') AS ready_id,
 to_regclass('logs_month_candidate') IS NOT NULL AS candidate,
 relrowsecurity OR relforcerowsecurity OR relhasrules OR relhastriggers OR relispartition OR relpersistence<>'p' OR relreplident<>'d'
 OR EXISTS (SELECT FROM pg_attribute WHERE attrelid=c.oid AND attnum>0 AND NOT attisdropped AND attgenerated<>'')
 OR EXISTS (SELECT FROM pg_publication_rel WHERE prrelid=c.oid)
 OR EXISTS (SELECT FROM pg_constraint WHERE conrelid=c.oid AND contype NOT IN ('p','n')) AS unsafe_features,
 (SELECT count(*) FROM pg_depend d WHERE d.refclassid='pg_class'::regclass AND d.refobjid=c.oid AND d.deptype='n') AS dependencies,
 (SELECT count(*) FROM pg_index WHERE indrelid=c.oid) AS indexes,
 (SELECT count(*) FROM pg_index WHERE indrelid=c.oid AND (NOT indisvalid OR NOT indisready OR (indisunique AND NOT indisprimary) OR indexprs IS NOT NULL OR indpred IS NOT NULL OR EXISTS (SELECT FROM unnest(indoption) opt WHERE opt<>0))) AS invalid_indexes,
 (SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND pid<>pg_backend_pid() AND backend_type='client backend' AND application_name<>'log_month_observer') AS other_clients
 FROM pg_class c WHERE c.oid='logs'::regclass`).Scan(&s).Error
	return s, err
}

// MaintainLogMonths requires an offline store. A SHARE fence prevents writes
// for the entire snapshot.
// Acquire ACCESS EXCLUSIVE only for the final transactional swap.
func MaintainLogMonths(ctx context.Context, db *gorm.DB, action string, progress logMonthProgress) error {
	if db == nil || db.Dialector.Name() != "postgres" || progress == nil {
		return ErrLogMonthGate
	}
	if action == "coverage" {
		now := time.Now()
		report, err := InspectLogMonthCoverage(ctx, db, now)
		if err != nil {
			return err
		}
		progress("coverage", report)
		if !report.Managed || report.discontinuous || report.Fallback || len(report.Missing) > 0 {
			return ErrLogMonthGate
		}
		return nil
	}
	write := action == "apply" || action == "rollback"
	if !write && action != "inspect" && action != "verify" {
		return ErrLogMonthGate
	}
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var ok bool
		if err := tx.Raw("SELECT current_setting('server_version_num')::int>=120000 AND current_schema()='public' AND 'logs'::regclass='public.logs'::regclass").Scan(&ok).Error; err != nil {
			return err
		}
		if !ok {
			return ErrLogMonthGate
		}
		if err := tx.Exec("SET LOCAL search_path = public").Error; err != nil {
			return err
		}
		if err := tx.Exec("SET LOCAL lock_timeout = '2s'").Error; err != nil {
			return err
		}
		if write {
			if err := tx.Exec("LOCK TABLE logs IN SHARE MODE NOWAIT").Error; err != nil {
				return err
			}
		}
		s, err := inspectLogMonthSource(tx)
		if err != nil {
			return err
		}
		progress("schema", s)
		if write && (!s.Owner || !s.Private || !s.Serial || s.Stages+s.Dependencies+s.OtherClients+s.InvalidIndexes != 0 || s.Candidate || s.UnsafeFeatures) {
			return fmt.Errorf("%w: clients, schema or pending reports", ErrLogMonthGate)
		}
		r, err := inventoryLogMonths(tx)
		progress("inventory", r)
		if err != nil {
			return err
		}
		switch action {
		case "inspect":
			return nil
		case "apply":
			if !s.Ordinary || !s.ReadyID || s.Prior {
				return ErrLogMonthGate
			}
			if err := buildOfflineLogMonths(ctx, tx, r, s.Indexes, progress, true); err != nil {
				return err
			}
		case "rollback":
			if !s.Partitioned || !s.Prior || !s.Serial {
				return ErrLogMonthGate
			}
			return restorePriorLogs(tx, r, progress)
		case "verify":
			if !s.Partitioned || !s.Prior || !s.Serial {
				return ErrLogMonthGate
			}
			if err := compareLogCopies(tx, "logs_prior", "logs"); err != nil {
				return err
			}
			progress("all_columns_equal", r.Rows)
		}
		return checkLogMonthLayout(tx, r, s.Indexes, progress)
	}, &sql.TxOptions{ReadOnly: !write})
	if err == nil {
		progress("completed", action)
	}
	return err
}

func inventoryLogMonths(tx *gorm.DB) (logMonthRange, error) {
	var r logMonthRange
	if err := tx.Model(&Log{}).Select("COUNT(*) AS rows, MIN(created_at) AS first_at, MAX(created_at) AS last_at, MIN(id) AS min_id, MAX(id) AS max_id, COUNT(*) FILTER(WHERE created_at IS NULL OR created_at<=0 OR id<=0) AS invalid").Scan(&r).Error; err != nil {
		return r, err
	}
	if r.Invalid != 0 || r.MaxID == math.MaxInt64 {
		return r, fmt.Errorf("%w: invalid created_at, id or exhausted id", ErrLogMonthGate)
	}
	return r, nil
}

// countClients is false only for gateway startup, where instance ownership
// and the startup advisory lock already exclude every log writer.
func buildOfflineLogMonths(ctx context.Context, tx *gorm.DB, r logMonthRange, indexCount int64, progress logMonthProgress, countClients bool) error {
	zone := UsageAnalyticsZone()
	now := time.Now().In(zone)
	current := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, zone)
	first := time.Unix(naturalMonthStartAt(r.FirstAt), 0).In(zone)
	if floor := current.AddDate(0, -3, 0); r.Rows == 0 || first.After(floor) {
		first = floor
	}
	until := current.AddDate(0, 3, 0)
	if last := time.Unix(naturalMonthStartAt(r.LastAt), 0).In(zone).AddDate(0, 1, 0); last.After(until) {
		until = last
	}
	months := 12*(until.Year()-first.Year()) + int(until.Month()-first.Month())
	if err := createLogMonthTree(ctx, tx, first, months); err != nil {
		return err
	}
	progress("month_tree", months)
	var total int64
	for at := first; at.Before(until); at = at.AddDate(0, 1, 0) {
		from, to := at.Unix(), at.AddDate(0, 1, 0).Unix()
		var copied int64
		if from <= r.LastAt && to > r.FirstAt {
			// Disjoint bounded ID ranges within a write-fenced table. Never resume
			// from a previous watermark or submit the same event twice.
			for lo := r.MinID; lo <= r.MaxID; {
				hi := lo + min(int64(99999), r.MaxID-lo)
				res := tx.Exec(`INSERT INTO logs_month_candidate OVERRIDING SYSTEM VALUE SELECT * FROM logs
     WHERE created_at>=? AND created_at<? AND id BETWEEN ? AND ?`, from, to, lo, hi)
				if res.Error != nil {
					return res.Error
				}
				copied += res.RowsAffected
				if copied > 0 && copied/1000000 > (copied-res.RowsAffected)/1000000 {
					progress("batch_"+at.Format("200601"), copied)
				}
				lo = hi + 1
			}
		}
		var count int64
		if err := tx.Table("logs_month_" + at.Format("200601")).Count(&count).Error; err != nil {
			return err
		}
		if count != copied {
			return fmt.Errorf("%w: monthly routing", ErrLogMonthGate)
		}
		total += count
		progress("copied_"+at.Format("200601"), count)
	}
	if total != r.Rows {
		return fmt.Errorf("%w: copy count", ErrLogMonthGate)
	}
	if err := tx.Exec("ALTER TABLE logs_month_candidate ADD PRIMARY KEY (id,created_at)").Error; err != nil {
		return err
	}
	progress("primary_key", total)
	if err := compareLogCopies(tx, "logs", "logs_month_candidate"); err != nil {
		return err
	}
	progress("all_columns_equal", total)
	indexes, err := buildLogCopyIndexes(tx, indexCount, progress)
	if err != nil {
		return err
	}
	if err := tx.Exec("ANALYZE logs_month_candidate").Error; err != nil {
		return err
	}
	if err := fenceLogSwap(tx, "logs_month_candidate", countClients); err != nil {
		return err
	}
	var high int64
	// Never move the sequence backward, even when it was set but not called.
	if err := tx.Raw("SELECT GREATEST(?,last_value-CASE WHEN is_called THEN 0 ELSE 1 END) FROM logs_id_seq", r.MaxID).Scan(&high).Error; err != nil {
		return err
	}
	if high >= math.MaxInt64 {
		return ErrLogMonthGate
	}
	if err := tx.Exec(fmt.Sprintf("ALTER TABLE logs_month_candidate ALTER COLUMN id RESTART WITH %d", high+1)).Error; err != nil {
		return err
	}
	for _, idx := range indexes {
		if err := swapLogIndexNames(tx, idx.Name, "prior_", "next_"); err != nil {
			return err
		}
	}
	if err := tx.Exec("ALTER TABLE logs RENAME TO logs_prior").Error; err != nil {
		return err
	}
	if err := tx.Exec("ALTER TABLE logs_month_candidate RENAME TO logs").Error; err != nil {
		return err
	}
	progress("next_id", high+1)
	return nil
}

func swapLogIndexNames(tx *gorm.DB, name, aside, restore string) error {
	q := pgx.Identifier{name}.Sanitize()
	if err := tx.Exec("ALTER INDEX " + q + " RENAME TO " + pgx.Identifier{aside + name}.Sanitize()).Error; err != nil {
		return err
	}
	return tx.Exec("ALTER INDEX " + pgx.Identifier{restore + name}.Sanitize() + " RENAME TO " + q).Error
}

func fenceLogSwap(tx *gorm.DB, other string, countClients bool) error {
	if err := tx.Exec("LOCK TABLE logs, " + pgx.Identifier{other}.Sanitize() + " IN ACCESS EXCLUSIVE MODE NOWAIT").Error; err != nil {
		return err
	}
	if !countClients {
		// A view may have been created while the gateway copied the logs.
		layout, err := inspectActiveLogLayout(tx)
		if err != nil {
			return err
		}
		if layout.Dependencies != 0 {
			return ErrLogMonthGate
		}
		return nil
	}
	// Do not reuse a pg_stat_activity snapshot acquired during preflight.
	if err := tx.Exec("SELECT pg_stat_clear_snapshot()").Error; err != nil {
		return err
	}
	s, err := inspectLogMonthSource(tx)
	if err != nil {
		return err
	}
	if s.OtherClients != 0 || s.Stages != 0 || s.Dependencies != 0 {
		return ErrLogMonthGate
	}
	return nil
}

// The original has a single-column primary key and the new copy has a
// composite primary key. A full bijection proves global ID uniqueness too.
func compareLogCopies(tx *gorm.DB, old, newTable string) error {
	if err := tx.Exec("SET LOCAL enable_hashjoin=off").Error; err != nil {
		return err
	}
	// Use both ID indexes, avoiding a sort of all wide payload columns.
	if err := tx.Exec("SET LOCAL enable_sort=off").Error; err != nil {
		return err
	}
	var differs bool
	err := tx.Raw("SELECT EXISTS (SELECT FROM " + pgx.Identifier{old}.Sanitize() + " a FULL JOIN " + pgx.Identifier{newTable}.Sanitize() +
		" b ON a.id=b.id WHERE a.id IS NULL OR b.id IS NULL OR ROW(a.*) IS DISTINCT FROM ROW(b.*))").Scan(&differs).Error
	if err != nil {
		return err
	}
	if differs {
		return fmt.Errorf("%w: original and partition rows differ", ErrLogMonthGate)
	}
	if err := tx.Exec("SET LOCAL enable_sort=on").Error; err != nil {
		return err
	}
	return tx.Exec("SET LOCAL enable_hashjoin=on").Error
}

func checkLogMonthLayout(tx *gorm.DB, r logMonthRange, indexes int64, progress logMonthProgress) error {
	managed, err := managedLogParent(tx)
	if err != nil {
		return err
	}
	if !managed {
		return ErrLogMonthGate
	}
	var healthy bool
	if err := tx.Raw(`SELECT NOT EXISTS(SELECT FROM logs_month_fallback) AND
  NOT EXISTS (SELECT FROM pg_partition_tree('logs') t JOIN pg_class c ON c.oid=t.relid
    WHERE c.relowner<>current_user::regrole OR c.relacl IS NOT NULL OR t.level>1 OR
    (SELECT count(*) FROM pg_index WHERE indrelid=c.oid AND indisvalid AND indisready)<>?)
  AND (SELECT count(*) FROM pg_index WHERE indrelid='logs_prior'::regclass)=?
  AND (SELECT count(*) FROM pg_index WHERE indrelid='logs'::regclass)=?`, indexes, indexes, indexes).Scan(&healthy).Error; err != nil {
		return err
	}
	if !healthy {
		return fmt.Errorf("%w: fallback, owner or indexes", ErrLogMonthGate)
	}
	var children []struct{ Name, Bounds string }
	if err := tx.Raw(`SELECT c.relname AS name,pg_get_expr(c.relpartbound,c.oid) AS bounds FROM pg_inherits i
 JOIN pg_class c ON c.oid=i.inhrelid WHERE i.inhparent='logs'::regclass ORDER BY c.relname`).Scan(&children).Error; err != nil {
		return err
	}
	var last, total int64
	for _, child := range children {
		if child.Name == "logs_month_fallback" && child.Bounds == "DEFAULT" {
			continue
		}
		month, err := time.ParseInLocation("200601", strings.TrimPrefix(child.Name, "logs_month_"), UsageAnalyticsZone())
		if err != nil || child.Name != "logs_month_"+month.Format("200601") || last != 0 && last != month.Unix() {
			return ErrLogMonthGate
		}
		last = month.AddDate(0, 1, 0).Unix()
		if strings.ReplaceAll(child.Bounds, "'", "") != fmt.Sprintf("FOR VALUES FROM (%d) TO (%d)", month.Unix(), last) {
			return fmt.Errorf("%w: month boundary", ErrLogMonthGate)
		}
		var count int64
		if err := tx.Table(child.Name).Count(&count).Error; err != nil {
			return err
		}
		total += count
		progress(child.Name, count)
	}
	if total != r.Rows {
		return fmt.Errorf("%w: monthly totals", ErrLogMonthGate)
	}
	var next int64
	if err := tx.Raw("SELECT last_value + is_called::int FROM logs_month_candidate_id_seq").Scan(&next).Error; err != nil {
		return err
	}
	if next <= r.MaxID {
		return fmt.Errorf("%w: sequence", ErrLogMonthGate)
	}
	progress("verified_next_id", next)
	return nil
}

// Bring back all post-cutover writes, including late arrivals in older months.
// Abort on any conflicting or missing original; never discard either copy.
func restorePriorLogs(tx *gorm.DB, r logMonthRange, progress logMonthProgress) error {
	if err := fenceLogSwap(tx, "logs_prior", true); err != nil {
		return err
	}
	var serial string
	if err := tx.Raw("SELECT pg_get_serial_sequence('logs_prior','id')").Scan(&serial).Error; err != nil {
		return err
	}
	if serial != "public.logs_id_seq" {
		return ErrLogMonthGate
	}
	result := tx.Exec(`INSERT INTO logs_prior SELECT l.* FROM logs l WHERE NOT EXISTS (SELECT FROM logs_prior p WHERE p.id=l.id)`)
	if result.Error != nil {
		return result.Error
	}
	progress("restored_new_rows", result.RowsAffected)
	if err := compareLogCopies(tx, "logs_prior", "logs"); err != nil {
		return err
	}
	var high int64
	if err := tx.Raw(`SELECT greatest(?,pg_sequence_last_value('logs_id_seq'::regclass),
 pg_sequence_last_value(pg_get_serial_sequence('logs','id')::regclass))`, r.MaxID).Scan(&high).Error; err != nil {
		return err
	}
	if high == math.MaxInt64 {
		return ErrLogMonthGate
	}
	if err := tx.Exec(fmt.Sprintf("ALTER SEQUENCE logs_id_seq RESTART WITH %d", high+1)).Error; err != nil {
		return err
	}
	var names []string
	if err := tx.Raw("SELECT c.relname FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid WHERE i.indrelid='logs'::regclass AND NOT i.indisprimary").Scan(&names).Error; err != nil {
		return err
	}
	for _, name := range names {
		if err := swapLogIndexNames(tx, name, "next_", "prior_"); err != nil {
			return err
		}
	}
	if err := tx.Exec("ALTER TABLE logs RENAME TO logs_month_candidate").Error; err != nil {
		return err
	}
	return tx.Exec("ALTER TABLE logs_prior RENAME TO logs").Error
}

type logCopyIndex struct{ Name, Columns string }

func buildLogCopyIndexes(tx *gorm.DB, indexCount int64, progress logMonthProgress) ([]logCopyIndex, error) {
	// Recreate only ordinary btree indexes. Reject expressions, partial indexes,
	// included columns and nonstandard sort semantics instead of losing them.
	var indexes []logCopyIndex
	if err := tx.Raw(`SELECT c.relname AS name, string_agg(quote_ident(a.attname), ', ' ORDER BY k.pos) AS columns
 FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid JOIN pg_am am ON am.oid=c.relam
 JOIN LATERAL unnest(i.indkey) WITH ORDINALITY k(attnum,pos) ON true
 JOIN pg_attribute a ON a.attrelid=i.indrelid AND a.attnum=k.attnum
 WHERE i.indrelid='logs'::regclass AND NOT i.indisprimary AND am.amname='btree' AND i.indnkeyatts=i.indnatts
 GROUP BY c.relname,i.indexrelid
 HAVING bool_and(pg_get_indexdef(i.indexrelid,k.pos::int,true)=quote_ident(a.attname))`).Scan(&indexes).Error; err != nil {
		return nil, err
	}
	if int64(len(indexes))+1 != indexCount {
		return nil, fmt.Errorf("%w: unsupported index", ErrLogMonthGate)
	}
	for i, idx := range indexes {
		if len(idx.Name) > 55 || strings.Contains(idx.Columns, "?") {
			return nil, ErrLogMonthGate
		}
		ddl := "CREATE INDEX " + pgx.Identifier{"next_" + idx.Name}.Sanitize() + " ON logs_month_candidate (" + idx.Columns + ")"
		if err := tx.Exec(ddl).Error; err != nil {
			return nil, err
		}
		if progress != nil {
			progress("secondary_indexes", i+1)
		}
	}
	return indexes, nil
}
