package model

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Only billing tables are fenced. Prepare the routing metadata separately:
// a long backfill must not keep the ALTER COLUMN locks on the source.
func prepareBillingMonths(tx *gorm.DB) error {
	for _, statement := range []string{
		"SET LOCAL search_path=public",
		"SET LOCAL lock_timeout='50ms'",
		"SET LOCAL statement_timeout='2s'",
		"LOCK TABLE billing_report_generations, billing_report_lines IN ACCESS EXCLUSIVE MODE NOWAIT",
		"ALTER TABLE billing_report_lines ADD COLUMN IF NOT EXISTS month_start bigint",
		"ALTER TABLE billing_report_generations ADD COLUMN IF NOT EXISTS month_start bigint",
		`UPDATE billing_report_generations SET month_start=extract(epoch FROM date_trunc('month',to_timestamp(start) AT TIME ZONE 'Asia/Shanghai') AT TIME ZONE 'Asia/Shanghai')::bigint WHERE month_start IS NULL OR month_start=0`,
		"ALTER TABLE billing_report_generations ALTER COLUMN month_start SET NOT NULL",
	} {
		if err := tx.Exec(statement).Error; err != nil {
			return err
		}
	}
	var prepared bool
	if err := tx.Raw(`SELECT EXISTS(SELECT FROM pg_constraint WHERE conrelid='billing_report_generations'::regclass AND conname='billing_month_identity')`).Scan(&prepared).Error; err != nil {
		return err
	}
	if prepared {
		return nil
	}
	for _, stmt := range []string{
		`ALTER TABLE billing_report_generations ADD CONSTRAINT billing_month_identity UNIQUE(id,month_start),
 ADD CONSTRAINT billing_month_date CHECK (start IS NOT NULL AND start>0 AND (start+28800)%86400=0 AND month_start=extract(epoch FROM date_trunc('month',to_timestamp(start) AT TIME ZONE 'Asia/Shanghai') AT TIME ZONE 'Asia/Shanghai')::bigint)`,
		`CREATE FUNCTION billing_month_freeze() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
 IF (OLD.id,OLD.start,OLD.month_start) IS DISTINCT FROM (NEW.id,NEW.start,NEW.month_start) THEN
 RAISE EXCEPTION 'immutable billing day'; END IF; RETURN NEW; END $$`,
		`CREATE TRIGGER billing_month_immutable BEFORE UPDATE OF id,start,month_start ON billing_report_generations FOR EACH ROW EXECUTE FUNCTION billing_month_freeze()`,
	} {
		if err := tx.Exec(stmt).Error; err != nil {
			return err
		}
	}
	return nil
}

func createBillingMonthTree(tx *gorm.DB, batches []billingReportGeneration, now time.Time) error {
	for _, statement := range []string{
		`CREATE TABLE billing_report_lines_candidate (LIKE billing_report_lines INCLUDING DEFAULTS INCLUDING STORAGE,
 PRIMARY KEY (generation,source_id,month_start),
 CONSTRAINT billing_lines_generation_month FOREIGN KEY (generation,month_start) REFERENCES billing_report_generations(id,month_start)) PARTITION BY RANGE(month_start)`,
		"CREATE INDEX ON billing_report_lines_candidate(generation,user_id,source_id)",
		"CREATE INDEX ON billing_report_lines_candidate(generation,channel_id,source_id)",
		"CREATE INDEX ON billing_report_lines_candidate(generation,user_id,fund_group,source_id)",
	} {
		if err := tx.Exec(statement).Error; err != nil {
			return err
		}
	}
	current := time.Unix(naturalMonthStartAt(now.Unix()), 0).In(UsageAnalyticsZone())
	months := map[int64]bool{}
	for n := -3; n <= 2; n++ {
		months[current.AddDate(0, n, 0).Unix()] = true
	}
	for _, g := range batches {
		months[naturalMonthStartAt(g.Start)] = true
	}
	for at := range months {
		if err := createBillingMonth(tx, "billing_report_lines_candidate", at); err != nil {
			return err
		}
	}
	return nil
}

func createBillingMonth(tx *gorm.DB, parent string, at int64) error {
	day := time.Unix(at, 0).In(UsageAnalyticsZone())
	if at != naturalMonthStartAt(at) || day.Year() < 1970 || day.Year() > 9999 {
		return ErrBillingMonthGate
	}
	return tx.Exec(fmt.Sprintf("CREATE TABLE billing_lines_%s PARTITION OF %s FOR VALUES FROM (%d) TO (%d)", day.Format("200601"), parent, at, day.AddDate(0, 1, 0).Unix())).Error
}

func maintainBillingLayout(ctx context.Context, db *gorm.DB, action string, m billingMonthInventory, progress func(string, any)) error {
	if action != "apply" && action != "rollback" && action != "verify" {
		return ErrBillingMonthGate
	}
	if action == "apply" {
		if !m.Ordinary || m.Prior {
			return ErrBillingMonthGate
		}
		if err := db.Transaction(prepareBillingMonths); err != nil {
			return err
		}
		progress("routing_metadata_ready", true)
	} else if !m.Partitioned || !m.Prior {
		return ErrBillingMonthGate
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		for _, s := range []string{"SET LOCAL search_path=public", "SET LOCAL lock_timeout='50ms'", "SET LOCAL statement_timeout='2s'", "SET LOCAL max_parallel_workers_per_gather=0"} {
			if err := tx.Exec(s).Error; err != nil {
				return err
			}
		}
		if action != "verify" {
			if err := tx.Exec("LOCK TABLE billing_report_generations,billing_report_heads,billing_report_lines,billing_review_guards,daily_report_export_references,daily_report_stages IN SHARE MODE NOWAIT").Error; err != nil {
				return err
			}
			if action == "rollback" {
				if err := tx.Exec("LOCK TABLE billing_report_lines_prior IN SHARE MODE NOWAIT").Error; err != nil {
					return err
				}
			}
		} else if err := tx.Exec("SET TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY").Error; err != nil {
			return err
		}
		check, err := inspectBillingMonths(tx)
		if err != nil {
			return err
		}
		if !check.Safe || !check.HasKey || check.Invalid != 0 || check.Candidate || check.Stages != 0 || check.Partitioned != m.Partitioned || check.Prior != m.Prior {
			return ErrBillingMonthGate
		}
		if action != "verify" && check.OtherClients > 0 {
			generation, err := comparisonMaintenance(tx)
			if err != nil {
				return err
			}
			if generation <= 0 {
				return ErrBillingMonthGate
			}
		}
		var batches []billingReportGeneration
		if err := tx.Order("month_start,id").Find(&batches).Error; err != nil {
			return err
		}
		source, target := "billing_report_lines", "billing_report_lines_candidate"
		if action == "apply" {
			if err := createBillingMonthTree(tx, batches, time.Now()); err != nil {
				return err
			}
		} else {
			if ok, err := managedBillingParent(tx); err != nil {
				return err
			} else if !ok {
				return ErrBillingMonthGate
			}
			source, target = "billing_report_lines_prior", "billing_report_lines"
		}
		if err := compareBillingMonths(ctx, tx, source, target, batches, action, progress); err != nil {
			return err
		}
		if action == "verify" {
			return nil
		}
		from, to := source, "billing_report_lines_prior"
		if action == "rollback" {
			from = target
			target = source
		}
		if err := tx.Exec("LOCK TABLE " + from + "," + target + " IN ACCESS EXCLUSIVE MODE NOWAIT").Error; err != nil {
			return err
		}
		if action == "rollback" {
			if err := retainBillingMonths(tx); err != nil {
				return err
			}
		} else if err := tx.Exec("ALTER TABLE " + from + " RENAME TO " + to).Error; err != nil {
			return err
		}
		if err := tx.Exec("ALTER TABLE " + target + " RENAME TO billing_report_lines").Error; err != nil {
			return err
		}
		ok, err := managedBillingParent(tx)
		if err != nil {
			return err
		}
		if ok != (action == "apply") {
			return ErrBillingMonthGate
		}
		return nil
	})
	if err == nil {
		progress("completed", action)
	}
	return err
}

// The old table may contain unkeyed rows. Derive the key exclusively from
// the generation. Compare every original column, including NULLs and exact
// text. Unique identities plus independent cardinalities prove both directions.
func compareBillingMonths(ctx context.Context, tx *gorm.DB, old, monthly string, batches []billingReportGeneration, action string, progress func(string, any)) error {
	columns, equal, err := billingCopyFields(tx)
	if err != nil {
		return err
	}
	var exact bool
	if err := tx.Raw(`SELECT (SELECT array_agg(attname::text ORDER BY attname) FROM pg_attribute WHERE attrelid=?::regclass AND attnum>0 AND NOT attisdropped) =
 (SELECT array_agg(attname::text ORDER BY attname) FROM pg_attribute WHERE attrelid=?::regclass AND attnum>0 AND NOT attisdropped)
 AND (SELECT count(*) FROM pg_attribute WHERE attrelid=?::regclass AND attnum>0 AND NOT attisdropped)=?`, old, monthly, old, strings.Count(columns, ",")+2).Scan(&exact).Error; err != nil {
		return err
	}
	if !exact {
		return ErrBillingMonthGate
	}
	// Read a page once. RETURNING contains the actual row produced by the
	// partition router. Compare on the server without a second index lookup.
	copyPage := "WITH a AS MATERIALIZED (SELECT * FROM " + old + ` WHERE generation=? AND source_id>? ORDER BY source_id LIMIT ?),
 b AS (INSERT INTO ` + monthly + " (" + columns + ",month_start) SELECT " + columns + `,? FROM a RETURNING *)
 SELECT count(*) AS scanned, coalesce(max(a.source_id),0) AS upper_id,
 count(*) FILTER (WHERE b.month_start=? AND (a.month_start IS NULL OR a.month_start=0 OR a.month_start=b.month_start)
 AND a.created_at>=? AND a.created_at<? AND ` + equal + ") AS matched FROM a LEFT JOIN b USING(generation,source_id)"
	foreground := common.CurrentReportForeground()
	var total int64
	last := time.Now()
	var priorRows, priorWal int64
	var waiting bool
	if err := tx.Raw("SELECT pg_wal_lsn_diff(pg_current_wal_insert_lsn(),'0/0')::bigint").Scan(&priorWal).Error; err != nil {
		return err
	}
	batchSize, pause := 1000, 10*time.Millisecond
	var busy bool
	// Online copies must leave headroom for settlement and log writes.
	// The offline command can use larger chunks only on a drained database.
	if action != "verify" {
		if err := tx.Raw("SELECT EXISTS(SELECT FROM pg_stat_activity WHERE datname=current_database() AND pid<>pg_backend_pid() AND backend_type='client backend' AND application_name NOT IN ('log_month_observer','billing_month_observer'))").Scan(&busy).Error; err != nil {
			return err
		}
		if busy {
			batchSize, pause = 64, 25*time.Millisecond
		}
	}
	for _, g := range batches {
		month := naturalMonthStartAt(g.Start)
		var cursor, count int64
		for {
			// Only background work yields. Continuous requests never have to
			// drain and the delay is bounded even at 100% writer occupancy.
			if common.ReportWriteActive() {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(3 * time.Millisecond):
				}
			}
			var matched int64
			if action == "apply" {
				var page struct{ Scanned, UpperID, Matched int64 }
				if err := executeDailyReportBatch(ctx, func(batch context.Context) error {
					return tx.WithContext(batch).Raw(copyPage, g.ID, cursor, batchSize, month, month, g.Start, g.Start+billingReportDaySeconds).Scan(&page).Error
				}); err != nil {
					return err
				}
				if page.Scanned == 0 {
					break
				}
				if page.Matched != page.Scanned || page.UpperID <= cursor {
					return ErrBillingMonthGate
				}
				cursor, matched = page.UpperID, page.Matched
			} else {
				var page struct{ UpperID, Scanned int64 }
				q := tx.Table(old).Where("generation=? AND source_id>?", g.ID, cursor)
				if action == "rollback" {
					q = tx.Table(monthly).Where("month_start=? AND generation=? AND source_id>?", month, g.ID, cursor)
				}
				if err := tx.Table("(?) batch", q.Select("source_id").Order("source_id").Limit(batchSize)).Select("coalesce(max(source_id),0) AS upper_id,count(*) AS scanned").Scan(&page).Error; err != nil {
					return err
				}
				if page.Scanned == 0 {
					break
				}
				upper := page.UpperID
				if action == "rollback" {
					if err := tx.Exec("INSERT INTO "+old+" ("+columns+",month_start) SELECT "+columns+",month_start FROM "+monthly+" WHERE generation=? AND month_start=? AND source_id>? AND source_id<=? ON CONFLICT (generation,source_id) DO NOTHING", g.ID, month, cursor, upper).Error; err != nil {
						return err
					}
				}
				if err := tx.Raw("SELECT count(*) FROM "+old+" a JOIN "+monthly+` b USING(generation,source_id)
 WHERE a.generation=? AND b.month_start=? AND a.source_id>? AND a.source_id<=? AND b.source_id>? AND b.source_id<=?
 AND a.created_at>=? AND a.created_at<? AND (a.month_start IS NULL OR a.month_start=0 OR a.month_start=b.month_start) AND `+equal,
					g.ID, month, cursor, upper, cursor, upper, g.Start, g.Start+billingReportDaySeconds).Scan(&matched).Error; err != nil {
					return err
				}
				if matched != page.Scanned {
					return ErrBillingMonthGate
				}
				cursor = upper
			}
			count += matched
			total += matched
			if time.Since(last) >= time.Second {
				if err := tx.Exec("SELECT pg_stat_clear_snapshot()").Error; err != nil {
					return err
				}
				var sample struct {
					Direct, Aborted, Waiters int64
					Wal, Replicas, MaxLagMS  int64
				}
				if err := tx.Raw(`WITH waiting AS (SELECT pid,wait_event_type,state FROM pg_stat_activity WHERE datname=current_database() AND pid<>pg_backend_pid())
				SELECT (SELECT count(*) FROM waiting WHERE wait_event_type='Lock') AS waiters,
				(SELECT count(*) FROM waiting WHERE wait_event_type='Lock' AND pg_backend_pid()=ANY(pg_blocking_pids(pid))) AS direct,
				(SELECT count(*) FROM waiting WHERE state='idle in transaction (aborted)') AS aborted,
				pg_wal_lsn_diff(pg_current_wal_insert_lsn(),'0/0')::bigint AS wal, count(*) AS replicas,
				coalesce(max(extract(epoch FROM replay_lag)*1000),0)::bigint AS max_lag_ms FROM pg_stat_replication`).Scan(&sample).Error; err != nil {
					return err
				}
				elapsed := time.Since(last).Seconds()
				progress("checked", map[string]int64{"rows": total, "rows_per_second": int64(float64(total-priorRows) / elapsed), "wal_per_second": int64(float64(sample.Wal-priorWal) / elapsed), "replicas": sample.Replicas, "lag_ms": sample.MaxLagMS, "waiters": sample.Waiters, "direct": sample.Direct, "aborted": sample.Aborted})
				walRate := float64(sample.Wal-priorWal) / elapsed
				// A maintenance blocker exits immediately. Transient unrelated
				// contention reduces the rate; sustained contention stops the copy.
				if sample.Direct > 0 || sample.Aborted > 0 || (waiting && sample.Waiters > 0) || sample.MaxLagMS > 2000 || (busy && walRate >= 24<<20) {
					return ErrDailyReportResourcePressure
				}
				live := common.CurrentReportForeground()
				slow := false
				for _, op := range []common.ReportForegroundOperation{common.ReportForegroundRequest, common.ReportForegroundSettlement, common.ReportForegroundLog} {
					now, prev := live.Operations[op], foreground.Operations[op]
					if now.Failed > prev.Failed {
						return ErrDailyReportResourcePressure
					}
					slow = slow || now.Slow > prev.Slow
				}
				foreground = live
				waiting = sample.Waiters > 0
				if busy || waiting {
					pause = 25 * time.Millisecond
					if slow || waiting || walRate >= 12<<20 {
						pause = 50 * time.Millisecond
					}
				}
				last, priorRows, priorWal = time.Now(), total, sample.Wal
			}
			if action != "verify" {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(pause):
				}
			}
		}
		if g.Published && count != g.Rows {
			if (g.HistoricalSource == dailyReportSourceDetails && g.Rows == 0 && count > 0) ||
				((g.HistoricalSource == dailyReportSourceSummary || g.HistoricalSource == dailyReportSourceMissing) && count == 0) {
				progress("historical_coverage_gap", count)
				continue
			}
			return ErrBillingMonthGate
		}
	}
	// Two independent whole-table counts are only used by the explicit
	// maintenance command. No cutover lock is held during verification.
	// Each full scan can take minutes on a large store. Restore the short
	// deadline below before acquiring the exclusive cutover lock.
	if err := tx.Exec("SET LOCAL statement_timeout='2h'").Error; err != nil {
		return err
	}
	for _, table := range []string{old, monthly} {
		var actual int64
		if err := tx.Table(table).Count(&actual).Error; err != nil {
			return err
		}
		if actual != total {
			return ErrBillingMonthGate
		}
	}
	if err := tx.Exec("SET LOCAL statement_timeout='2s'").Error; err != nil {
		return err
	}
	progress("all_columns_equal", total)
	return nil
}

// Retain all rows in a private namespace. An inactive copy must neither pin
// active generations through a foreign key nor occupy future partition names.
func retainBillingMonths(tx *gorm.DB) error {
	var id int64
	if err := tx.Raw("SELECT txid_current()").Scan(&id).Error; err != nil {
		return err
	}
	schema := fmt.Sprintf("billing_retained_%d", id)
	if err := tx.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		return err
	}
	if err := tx.Exec("REVOKE ALL ON SCHEMA " + schema + " FROM PUBLIC").Error; err != nil {
		return err
	}
	if err := tx.Exec("ALTER TABLE billing_report_lines DROP CONSTRAINT billing_lines_generation_month").Error; err != nil {
		return err
	}
	var parts []string
	if err := tx.Raw("SELECT quote_ident(relname) FROM pg_inherits JOIN pg_class ON inhrelid=oid WHERE inhparent='public.billing_report_lines'::regclass").Scan(&parts).Error; err != nil {
		return err
	}
	for _, part := range append(parts, "billing_report_lines") {
		if err := tx.Exec("ALTER TABLE public." + part + " SET SCHEMA " + schema).Error; err != nil {
			return err
		}
	}
	return nil
}

func billingCopyFields(tx *gorm.DB) (string, string, error) {
	stmt := &gorm.Statement{DB: tx}
	if err := stmt.Parse(&billingReportLine{}); err != nil {
		return "", "", err
	}
	var fields, prior, current []string
	for _, key := range stmt.Schema.DBNames {
		if key == "month_start" {
			continue
		}
		name := stmt.Quote(key)
		fields = append(fields, name)
		prior = append(prior, "a."+name)
		current = append(current, "b."+name)
	}
	equal := "ROW(" + strings.Join(prior, ",") + ") IS NOT DISTINCT FROM ROW(" + strings.Join(current, ",") + ")"
	return strings.Join(fields, ","), equal, nil
}
