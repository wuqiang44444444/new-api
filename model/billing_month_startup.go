package model

import (
	"context"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// A committed cursor and its candidate rows always move together. No guard
// touches logs, balances, tasks or delivery. Unexpected source writes are
// allowed and invalidate the private copy, even below the cursor.
func prepareBillingCopy(tx *gorm.DB, fence func(*gorm.DB) error) error {
	if err := prepareBillingMonths(tx); err != nil {
		return err
	}
	m, err := inspectBillingMonths(tx)
	if err != nil {
		return err
	}
	if !m.Safe || !m.Ordinary || m.Prior || m.Candidate || m.Stages != 0 || m.Invalid != 0 {
		return ErrBillingMonthGate
	}
	var batches []billingReportGeneration
	if err := tx.Find(&batches).Error; err != nil {
		return err
	}
	if err := createBillingMonthTree(tx, batches, time.Now()); err != nil {
		return err
	}
	for _, q := range []string{
		`CREATE TABLE billing_copy_progress(id int PRIMARY KEY CHECK(id=1),source_table oid NOT NULL,target_table oid NOT NULL,tree oid[] NOT NULL,
    dirty boolean NOT NULL DEFAULT false, last_generation varchar(32) NOT NULL DEFAULT '', last_id bigint NOT NULL DEFAULT 0,
    total bigint NOT NULL DEFAULT 0, counts jsonb NOT NULL DEFAULT '{}')`,
		`INSERT INTO billing_copy_progress(id,source_table,target_table,tree) VALUES(1,'billing_report_lines'::regclass,'billing_report_lines_candidate'::regclass,
    ARRAY(SELECT relid::oid FROM pg_partition_tree('billing_report_lines_candidate') ORDER BY relid::oid))`,
		`CREATE FUNCTION billing_copy_dirty() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
    IF TG_TABLE_NAME <> 'billing_report_lines' AND TG_TABLE_NAME <> 'billing_report_generations' AND current_setting('billing.copy_worker',true)='on' THEN RETURN NULL; END IF;
    UPDATE public.billing_copy_progress SET dirty=true WHERE id=1;
    IF NOT FOUND THEN RAISE EXCEPTION 'missing billing copy cursor'; END IF;
    RETURN NULL; END $$`,
		`CREATE TRIGGER billing_copy_dirty AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON billing_report_lines FOR EACH STATEMENT EXECUTE FUNCTION billing_copy_dirty()`,
		`CREATE TRIGGER billing_copy_dirty AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON billing_report_generations FOR EACH STATEMENT EXECUTE FUNCTION billing_copy_dirty()`,
	} {
		if err := tx.Exec(q).Error; err != nil {
			return err
		}
	}
	if err := billingCandidateTriggers(tx, true); err != nil {
		return err
	}
	return fence(lockForUpdate(tx))
}

// Cover direct writes to a leaf too. PostgreSQL statement triggers on
// the parent alone would miss them.
func billingCandidateTriggers(tx *gorm.DB, install bool) error {
	var tables []string
	if err := tx.Raw("SELECT relid::regclass::text FROM pg_partition_tree('public.billing_report_lines_candidate')").Scan(&tables).Error; err != nil {
		return err
	}
	for _, name := range tables {
		q := "DROP TRIGGER billing_copy_dirty ON " + name
		if install {
			q = "CREATE TRIGGER billing_copy_dirty AFTER INSERT OR UPDATE OR DELETE OR TRUNCATE ON " + name + " FOR EACH STATEMENT EXECUTE FUNCTION billing_copy_dirty()"
		}
		if err := tx.Exec(q).Error; err != nil {
			return err
		}
	}
	return nil
}

type billingCopyCursor struct {
	LastGeneration string
	LastID, Total  int64
	Dirty          bool
}

func billingCopyPosition(tx *gorm.DB) (billingCopyCursor, error) {
	var c billingCopyCursor
	err := lockForUpdate(tx.Table("billing_copy_progress").Select("last_generation,last_id,total,dirty")).Where("id=1 AND source_table='public.billing_report_lines'::regclass AND target_table='public.billing_report_lines_candidate'::regclass").Take(&c).Error
	return c, err
}

func finishBillingCopy(tx *gorm.DB, expected int64, fence func(*gorm.DB) error) error {
	if err := tx.Exec("LOCK TABLE billing_report_generations,billing_report_heads,billing_review_guards,daily_report_export_references,daily_report_stages IN SHARE MODE NOWAIT").Error; err != nil {
		return err
	}
	if err := tx.Exec("LOCK TABLE billing_report_lines,billing_report_lines_candidate IN ACCESS EXCLUSIVE MODE NOWAIT").Error; err != nil {
		return err
	}
	c, err := billingCopyPosition(tx)
	if err != nil {
		return err
	}
	if c.Dirty || c.Total != expected {
		return ErrBillingMonthGate
	}
	m, err := inspectBillingMonths(tx)
	if err != nil {
		return err
	}
	if !m.Safe || !m.Ordinary || !m.Candidate || m.Prior || m.Stages != 0 || m.Invalid != 0 {
		return ErrBillingMonthGate
	}
	var valid bool
	if err := tx.Raw(`SELECT NOT EXISTS(SELECT FROM billing_report_lines WHERE (generation,source_id)<=('',0))
 AND NOT EXISTS(SELECT FROM billing_report_lines WHERE (generation,source_id)>(?,?))
 AND (SELECT tree=ARRAY(SELECT relid::oid FROM pg_partition_tree('billing_report_lines_candidate') ORDER BY relid::oid)
 AND cardinality(tree)+2=(SELECT count(*) FROM pg_trigger WHERE (tgrelid=ANY(p.tree) OR tgrelid IN ('billing_report_lines'::regclass,'billing_report_generations'::regclass))
 AND tgname='billing_copy_dirty' AND tgenabled='O' AND tgfoid='billing_copy_dirty()'::regprocedure)
 FROM billing_copy_progress p WHERE id=1)
 AND NOT EXISTS(SELECT FROM billing_report_generations g CROSS JOIN billing_copy_progress p
 WHERE g.published AND g.rows IS DISTINCT FROM coalesce((p.counts->>g.id)::bigint,0)
 AND NOT (coalesce(g.historical_source,'')=? AND g.rows=0 AND (p.counts->>g.id)::bigint IS NOT NULL)
 AND NOT (coalesce(g.historical_source,'') IN (?,?) AND p.counts->>g.id IS NULL))`, c.LastGeneration, c.LastID, dailyReportSourceDetails, dailyReportSourceSummary, dailyReportSourceMissing).Scan(&valid).Error; err != nil {
		return err
	}
	if !valid {
		return ErrBillingMonthGate
	}
	if err := fence(lockForUpdate(tx)); err != nil {
		return err
	}
	if err := billingCandidateTriggers(tx, false); err != nil {
		return err
	}
	for _, q := range []string{
		"DROP TRIGGER billing_copy_dirty ON billing_report_lines",
		"DROP TRIGGER billing_copy_dirty ON billing_report_generations",
		"DROP FUNCTION billing_copy_dirty()",
		"ALTER TABLE billing_report_lines RENAME TO billing_report_lines_prior",
		"ALTER TABLE billing_report_lines_candidate RENAME TO billing_report_lines",
		"DROP TABLE billing_copy_progress",
	} {
		if err := tx.Exec(q).Error; err != nil {
			return err
		}
	}
	ok, err := managedBillingParent(tx)
	if err != nil {
		return err
	}
	if !ok {
		return ErrBillingMonthGate
	}
	return nil
}

func resumeBillingCopy(ctx context.Context, db *gorm.DB, progress func(string, any), fence func(*gorm.DB) error) error {
	m, err := inspectBillingMonths(db)
	if err != nil {
		return err
	}
	if !m.Safe || !m.Ordinary || m.Prior || m.Stages != 0 || m.Invalid != 0 {
		return ErrBillingMonthGate
	}
	progress("inventory", m)
	if !m.Candidate {
		if err := executeDailyReportBatch(ctx, func(batch context.Context) error {
			return db.WithContext(batch).Transaction(func(tx *gorm.DB) error { return prepareBillingCopy(tx, fence) })
		}); err != nil {
			return err
		}
	}
	columns, equal, err := billingCopyFields(db)
	if err != nil {
		return err
	}
	var valid bool
	if err := db.Raw(`SELECT (SELECT count(*) FROM pg_trigger WHERE tgrelid IN ('billing_report_lines'::regclass,'billing_report_generations'::regclass)
 AND tgname='billing_copy_dirty' AND tgenabled='O' AND tgfoid='billing_copy_dirty()'::regprocedure)=2
 AND (SELECT count(*) FROM pg_attribute WHERE attrelid='billing_report_lines'::regclass AND attnum>0 AND NOT attisdropped)=?`, strings.Count(columns, ",")+2).Scan(&valid).Error; err != nil {
		return err
	}
	if !valid {
		return ErrBillingMonthGate
	}
	// The source PK supplies a total order. Missing generations and invalid
	// dates fail the entire page, including its cursor update.
	copyPage := `WITH a AS MATERIALIZED (SELECT l.*,g.start AS day_start,g.month_start AS assigned FROM
 (SELECT * FROM billing_report_lines WHERE (generation,source_id)>(?,?) ORDER BY generation,source_id LIMIT ?) l
 LEFT JOIN billing_report_generations g ON g.id=l.generation),
 b AS (INSERT INTO billing_report_lines_candidate (` + columns + `,month_start) SELECT ` + columns + `,assigned FROM a RETURNING *),
 counted AS (SELECT generation,count(*) AS n FROM a GROUP BY generation),
 verified AS (SELECT count(*) AS n, count(*) FILTER (WHERE b.month_start=a.assigned AND (a.month_start IS NULL OR a.month_start=0 OR a.month_start=b.month_start)
 AND a.source_id>0 AND a.created_at>=a.day_start AND a.created_at<a.day_start+86400 AND ` + equal + `) AS matched FROM a LEFT JOIN b USING(generation,source_id))
 UPDATE billing_copy_progress p SET total=total+v.n,
 counts=counts || (SELECT jsonb_object_agg(generation,coalesce((p.counts->>generation)::bigint,0)+n) FROM counted),
 (last_generation,last_id)=(SELECT generation,source_id FROM a ORDER BY generation DESC,source_id DESC LIMIT 1)
 FROM verified v WHERE p.id=1 AND v.n>0 AND v.n=v.matched RETURNING total`
	last := time.Now()
	var total int64
	for {
		done := false
		size, delay := 128, 30*time.Millisecond
		if common.CurrentReportForeground().Active == 0 && !common.ReportWriteActive() {
			size, delay = 256, 20*time.Millisecond
		}
		err := executeDailyReportBatch(ctx, func(batch context.Context) error {
			return db.WithContext(batch).Transaction(func(tx *gorm.DB) error {
				if err := tx.Exec("SELECT set_config('lock_timeout','30ms',true),set_config('search_path','public',true),set_config('billing.copy_worker','on',true)").Error; err != nil {
					return err
				}
				c, err := billingCopyPosition(tx)
				if err != nil {
					return err
				}
				if err := fence(lockForUpdate(tx)); err != nil {
					return err
				}
				if c.Dirty {
					if err := tx.Exec("LOCK TABLE billing_report_lines_candidate IN ACCESS EXCLUSIVE MODE NOWAIT").Error; err != nil {
						return err
					}
					var intact bool
					if err := tx.Raw("SELECT tree=ARRAY(SELECT relid::oid FROM pg_partition_tree('billing_report_lines_candidate') ORDER BY relid::oid) FROM billing_copy_progress WHERE id=1").Scan(&intact).Error; err != nil {
						return err
					}
					if !intact {
						return ErrBillingMonthGate
					}
					if err := tx.Exec("TRUNCATE billing_report_lines_candidate").Error; err != nil {
						return err
					}
					if err := tx.Exec("UPDATE billing_copy_progress SET dirty=false,total=0,counts='{}',last_generation='',last_id=0").Error; err != nil {
						return err
					}
					c = billingCopyCursor{}
				}
				total = c.Total
				r := tx.Raw(copyPage, c.LastGeneration, c.LastID, size).Scan(&total)
				if r.Error != nil {
					return r.Error
				}
				if r.RowsAffected == 0 {
					var more bool
					if err := tx.Raw("SELECT EXISTS(SELECT FROM billing_report_lines WHERE (generation,source_id)>(?,?))", c.LastGeneration, c.LastID).Scan(&more).Error; err != nil {
						return err
					}
					if more {
						return ErrBillingMonthGate
					}
					done = true
				}
				return nil
			})
		})
		if err != nil {
			return err
		}
		if done {
			break
		}
		if time.Since(last) >= time.Second {
			progress("checked", map[string]int64{"rows": total})
			last = time.Now()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
	progress("all_columns_equal", total)
	err = executeDailyReportBatch(ctx, func(batch context.Context) error {
		return db.WithContext(batch).Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("SELECT set_config('lock_timeout','30ms',true),set_config('search_path','public',true),set_config('billing.copy_worker','on',true)").Error; err != nil {
				return err
			}
			return finishBillingCopy(tx, total, fence)
		})
	})
	if err == nil {
		progress("completed", total)
	}
	return err
}
