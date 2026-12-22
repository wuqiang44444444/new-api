package model

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// The online catalog is authoritative. A receipt in SQLite alone is never
// permission to redirect a reader or to detach a partition.
type monthArchiveRoute struct {
	ArchiveReceipt `gorm:"embedded"`
	SourceOID      int64 `gorm:"column:source_oid"`
	DetachedAt     int64
	RetryAfter     int64
	State          string
	Changed        bool
}

func archivePartition(dataset string, month int64) (string, string, error) {
	if _, err := archiveWindow(month, dataset); err != nil {
		return "", "", err
	}
	suffix := time.Unix(month, 0).In(UsageAnalyticsZone()).Format("200601")
	if archiveDataset(dataset) == "logs" {
		return "logs", "logs_month_" + suffix, nil
	}
	return "billing_report_lines", "billing_lines_" + suffix, nil
}

// pg_trigger.tgtype is a bitmask. Require exactly the two guards installed
// below, including their timing and events (row I/U/D and statement TRUNCATE).
const archiveGuardsSQL = `(SELECT count(*)=2 AND bool_and(
  tgenabled='O' AND tgfoid IS NOT DISTINCT FROM to_regprocedure('public.mark_month_archive_dirty()')
  AND tgqual IS NULL AND tgnargs=0 AND tgattr=''::int2vector AND
  ((tgname='archive_change' AND tgtype=29) OR (tgname='archive_truncate' AND tgtype=32)))
  FROM pg_trigger WHERE tgrelid=c.oid AND NOT tgisinternal)`

// Guard only a closed leaf. Dirty evidence is transactional and includes
// late low IDs, updates, deletes and TRUNCATE. No trigger on the hot parent.
func markArchiveSource(tx *gorm.DB, r *monthArchiveRoute) error {
	parent, leaf, err := archivePartition(r.Dataset, r.Month)
	if err != nil {
		return err
	}
	end, _ := archiveWindow(r.Month, r.Dataset)
	if err := tx.Exec("SET LOCAL lock_timeout='20ms'").Error; err != nil {
		return err
	}
	if err := tx.Exec("LOCK TABLE public." + leaf + " IN SHARE ROW EXCLUSIVE MODE NOWAIT").Error; err != nil {
		return err
	}
	bounds := fmt.Sprintf("FOR VALUES FROM (%d) TO (%d)", r.Month, end)
	if err := tx.Raw(`SELECT c.oid::bigint FROM pg_inherits i JOIN pg_class c ON c.oid=i.inhrelid WHERE i.inhparent=?::regclass
 AND c.oid=?::regclass AND c.relkind='r' AND replace(pg_get_expr(c.relpartbound,c.oid),'''','')=?`, "public."+parent, "public."+leaf, bounds).Scan(&r.SourceOID).Error; err != nil {
		return err
	}
	if r.SourceOID == 0 {
		return errArchiveIntegrity
	}
	r.State = "copying"
	if err := tx.Create(r).Error; err != nil {
		return err
	}
	for _, q := range []string{
		`CREATE OR REPLACE FUNCTION public.mark_month_archive_dirty() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
 UPDATE public.month_archive_routes SET changed=true WHERE source_oid=TG_RELID AND state='copying';
 IF NOT FOUND THEN RAISE EXCEPTION 'sealed archive'; END IF; RETURN NULL; END $$`,
		"CREATE TRIGGER archive_change AFTER INSERT OR DELETE OR UPDATE ON public." + leaf + " FOR EACH ROW EXECUTE FUNCTION public.mark_month_archive_dirty()",
		"CREATE TRIGGER archive_truncate AFTER TRUNCATE ON public." + leaf + " FOR EACH STATEMENT EXECUTE FUNCTION public.mark_month_archive_dirty()",
	} {
		if err := tx.Exec(q).Error; err != nil {
			return err
		}
	}
	return nil
}

// Ordered, restartable pages. Re-read the source prefix on retry so even a
// stale cursor or changed metadata cannot silently validate an old file.
func stageArchiveMonth(ctx context.Context, pg *gorm.DB, path string, r monthArchiveRoute) (ArchiveReceipt, error) {
	a := ArchiveReceipt{Month: r.Month, Dataset: r.Dataset, Format: 2}
	end, err := archiveWindow(a.Month, a.Dataset)
	if err != nil {
		return a, err
	}
	db, closeDB, err := openMonthArchive(path, true)
	if err != nil {
		return a, err
	}
	defer closeDB()
	db = db.WithContext(ctx)
	if err := db.Exec("CREATE INDEX IF NOT EXISTS archive_event_source ON archive_entries(dataset,source_id,month)").Error; err != nil {
		return a, err
	}
	if archiveDataset(a.Dataset) == "logs" {
		// Upgrade legacy files atomically. A base month and every subsequent
		// seal share one ID namespace, regardless of their insertion order.
		if err := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("CREATE UNIQUE INDEX IF NOT EXISTS archive_log_source ON archive_entries(source_id) WHERE kind='log'").Error; err != nil {
				return err
			}
			return tx.Exec("DROP INDEX IF EXISTS archive_log_identity").Error
		}); err != nil {
			return a, err
		}
	}
	var old []ArchiveReceipt
	if err := db.Where("month=? AND dataset=?", a.Month, a.Dataset).Find(&old).Error; err != nil {
		return a, err
	}
	h := sha256.New()
	var id, created int64
	var generation string
	var existing int64
	if err := db.Model(&archiveEntry{}).Where("month=? AND dataset=?", a.Month, a.Dataset).Select("coalesce(max(sequence),0)").Scan(&existing).Error; err != nil {
		return a, err
	}
	for {
		var entries []archiveEntry
		err = executeDailyReportBatch(ctx, func(batch context.Context) error {
			src := pg.WithContext(batch)
			if archiveDataset(a.Dataset) == "logs" {
				var rows []Log
				q := src.Where("created_at>=? AND created_at<?", a.Month, end)
				if a.Events > 0 {
					q = q.Where("(id,created_at)>(?,?)", id, created)
				}
				if err := q.Order("id,created_at").Limit(128).Find(&rows).Error; err != nil {
					return err
				}
				for _, l := range rows {
					if int64(l.Id) <= id {
						return errArchiveIntegrity
					}
					raw, err := common.Marshal(l)
					if err != nil {
						return err
					}
					var check Log
					if common.Unmarshal(raw, &check) != nil || check != l {
						return errArchiveIntegrity
					}
					id, created = int64(l.Id), l.CreatedAt
					entries = append(entries, archiveEntry{TaskEvent: archiveTaskKey(l.RequestId), Kind: "log", SourceID: id, CreatedAt: created, UserID: l.UserId, TokenID: l.TokenId, Payload: raw})
				}
			} else {
				var rows []billingReportLine
				q := src.Where("month_start=?", a.Month)
				if a.Events > 0 {
					q = q.Where("(generation,source_id)>(?,?)", generation, id)
				}
				if err := q.Order("generation,source_id").Limit(128).Find(&rows).Error; err != nil {
					return err
				}
				for _, l := range rows {
					raw, err := common.Marshal(l)
					if err != nil {
						return err
					}
					var check billingReportLine
					if common.Unmarshal(raw, &check) != nil || check != l {
						return errArchiveIntegrity
					}
					generation, id = l.Generation, l.SourceID
					entries = append(entries, archiveEntry{Kind: "line", SourceID: id, CreatedAt: l.CreatedAt, UserID: l.UserID, TokenID: l.TokenID, Payload: raw})
				}
			}
			return nil
		})
		if err != nil {
			return a, err
		}
		if len(entries) == 0 {
			break
		}
		for i := range entries {
			e := &entries[i]
			e.Month, e.Dataset, e.Sequence = a.Month, a.Dataset, a.Entries+1
			if err := a.observe(*e, h, nil); err != nil {
				return a, err
			}
		}
		if entries[0].Sequence <= existing {
			var found []archiveEntry
			if err := db.Where("month=? AND dataset=? AND sequence BETWEEN ? AND ?", a.Month, a.Dataset, entries[0].Sequence, a.Entries).Order("sequence").Find(&found).Error; err != nil {
				return a, err
			}
			if len(found) != len(entries) {
				return a, errArchiveIntegrity
			}
			for i, x := range found {
				if !bytes.Equal(x.Payload, entries[i].Payload) {
					return a, errArchiveIntegrity
				}
			}
		} else if len(old) != 0 {
			return a, errArchiveIntegrity
		} else if err := db.CreateInBatches(&entries, 64).Error; err != nil {
			if strings.Contains(err.Error(), "UNIQUE constraint failed: archive_entries.") {
				return a, errArchiveIntegrity
			}
			return a, err
		}
		select {
		case <-ctx.Done():
			return a, ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
	if a.Events == 0 {
		return a, errArchiveIntegrity
	}
	if a.Dataset == "billing" {
		// Keep every generation referenced by exports.
		// The online metadata remains the source of authorization.
		save := func(dst *gorm.DB) error {
			w := archiveMonthWriter{db: dst, receipt: &a, digest: h}
			ids := pg.Model(&billingReportGeneration{}).Select("id").Where("month_start=?", a.Month)
			for _, p := range []struct {
				kind string
				q    *gorm.DB
			}{
				{"head", pg.Model(&billingReportHead{}).Where("start>=? AND start<?", a.Month, end).Order("start")},
				{"generation", pg.Model(&billingReportGeneration{}).Where("month_start=?", a.Month).Order("start,id")},
				{"day_part", pg.Model(&billingReportDayPart{}).Where("generation IN (?)", ids).Order("generation")},
				{"customer", pg.Model(&billingReportCustomerDay{}).Where("generation IN (?)", ids).Order("generation,user_id")},
				{"upstream", pg.Model(&billingReportUpstreamDay{}).Where("generation IN (?)", ids).Order("generation,channel_id")},
				{"payload", pg.Model(&dailyReportPayloadPart{}).Where("generation IN (?)", ids).Order("generation,kind,scope_id,part")},
			} {
				if err := executeDailyReportBatch(ctx, func(batch context.Context) error { return w.copyMetadata(p.kind, p.q.WithContext(batch)) }); err != nil {
					return err
				}
			}
			return w.flush()
		}
		if len(old) == 0 {
			if err := db.Transaction(func(tx *gorm.DB) error {
				if err := tx.Where("month=? AND dataset=? AND sequence>?", a.Month, a.Dataset, a.Events).Delete(&archiveEntry{}).Error; err != nil {
					return err
				}
				return save(tx)
			}); err != nil {
				return a, err
			}
		} else {
			// Recompute metadata without publishing a second version.
			if err := save(nil); err != nil {
				return a, err
			}
		}
	}
	a.Digest = fmt.Sprintf("%x", h.Sum(nil))
	if len(old) == 0 {
		if err := db.Create(&a).Error; err != nil {
			return a, err
		}
	} else if old[0] != a {
		return a, errArchiveIntegrity
	}
	return a, checkArchiveFile(ctx, path, a)
}

// Reconcile signed amounts and cardinality from the physical source alone.
// Online corrections in a replacement leaf can never compensate for a missing
// archived row. Use independent narrow pages, before detaching the source.
func reconcileArchiveSource(ctx context.Context, pg *gorm.DB, r monthArchiveRoute) error {
	_, leaf, err := archivePartition(r.Dataset, r.Month)
	if err != nil {
		return err
	}
	var cursor struct {
		ID, At, Charge int64
		Generation     string
	}
	var n, debits, refunds int64
	for {
		page := make([]struct {
			ID, At, Charge int64
			Generation     string
		}, 0, 2048)
		err := executeDailyReportBatch(ctx, func(batch context.Context) error {
			q := pg.WithContext(batch).Table("public." + leaf)
			if archiveDataset(r.Dataset) == "logs" {
				q = q.Select("id, created_at AS at, CASE type WHEN ? THEN quota::bigint WHEN ? THEN -quota::bigint ELSE 0 END AS charge", LogTypeConsume, LogTypeRefund).Order("id,created_at")
				if n > 0 {
					q = q.Where("(id,created_at)>(?,?)", cursor.ID, cursor.At)
				}
			} else {
				q = q.Select("generation,source_id AS id,customer_charge AS charge").Order("generation,source_id")
				if n > 0 {
					q = q.Where("(generation,source_id)>(?,?)", cursor.Generation, cursor.ID)
				}
			}
			return q.Limit(cap(page)).Scan(&page).Error
		})
		if err != nil {
			return err
		}
		for _, row := range page {
			if row.ID <= 0 {
				return errArchiveIntegrity
			}
			if row.Charge >= 0 {
				debits += row.Charge
			} else {
				refunds -= row.Charge
			}
			if debits < 0 || refunds < 0 {
				return errArchiveIntegrity
			}
			n++
			cursor = row
		}
		if len(page) < 2048 {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
	if r.Events != n || r.Debits != debits || r.Refunds != refunds {
		return errArchiveIntegrity
	}
	return nil
}

// Yield between file batches too. The shared admission gate observes live
// settlement latency even during a long local digest scan.
func archiveIOPause(ctx context.Context) error {
	if _, ok := ctx.Value(dailyReportBatchExecutorKey{}).(func(context.Context, func(context.Context) error) error); !ok {
		return ctx.Err()
	}
	if err := executeDailyReportBatch(ctx, func(batch context.Context) error { return batch.Err() }); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(3 * time.Millisecond):
		return nil
	}
}

// A hole between published rounds must fail closed on read, restore and reseal.
func completeArchiveRounds(routes []monthArchiveRoute) bool {
	rounds := map[int64]map[string]bool{}
	for _, r := range routes {
		if r.Dataset == "billing" {
			continue
		}
		if rounds[r.Month] == nil {
			rounds[r.Month] = map[string]bool{}
		}
		rounds[r.Month][r.Dataset] = true
	}
	for _, keys := range rounds {
		if !keys["logs"] {
			return false
		}
		for i := 1; i < len(keys); i++ {
			if !keys[fmt.Sprintf("logs.%d", i)] {
				return false
			}
		}
	}
	return true
}

// Only the private, unpublished round can be discarded. Recheck ownership
// per page. Never hold a route row across a whole month of SQLite deletes.
func discardDirtyArchive(ctx context.Context, pg *gorm.DB, path string, r monthArchiveRoute) error {
	parent, leaf, err := archivePartition(r.Dataset, r.Month)
	if err != nil {
		return err
	}
	cold, closeCold, err := openMonthArchive(path, true)
	if err != nil {
		return err
	}
	defer closeCold()
	for {
		if err := usageReportBeforeBatch(ctx); err != nil {
			return err
		}
		done := false
		err := executeDailyReportBatch(ctx, func(batch context.Context) error {
			batch, cancel := context.WithTimeout(batch, 250*time.Millisecond)
			defer cancel()
			return pg.WithContext(batch).Transaction(func(tx *gorm.DB) error {
				var current monthArchiveRoute
				if err := lockForUpdate(tx).Where("month=? AND dataset=? AND state='copying' AND source_oid=? AND changed", r.Month, r.Dataset, r.SourceOID).Take(&current).Error; err != nil {
					return err
				}
				var guarded bool
				if err := tx.Raw("SELECT EXISTS(SELECT 1 FROM pg_inherits i JOIN pg_class c ON c.oid=i.inhrelid WHERE i.inhparent=to_regclass(?) AND c.oid=to_regclass(?) AND c.oid=? AND "+archiveGuardsSQL+")", "public."+parent, "public."+leaf, r.SourceOID).Scan(&guarded).Error; err != nil {
					return err
				}
				if !guarded || current.DetachedAt != 0 || current.Digest != "" {
					return errArchiveIntegrity
				}
				if err := cold.WithContext(batch).Transaction(func(db *gorm.DB) error {
					// Only an unpublished draft with its original, guarded
					// partition still attached can be invalidated.
					if err := db.Where("month=? AND dataset=?", r.Month, r.Dataset).Delete(&ArchiveReceipt{}).Error; err != nil {
						return err
					}
					removed := db.Exec("DELETE FROM archive_entries WHERE rowid IN (SELECT rowid FROM archive_entries WHERE month=? AND dataset=? LIMIT 128)", r.Month, r.Dataset)
					done = removed.RowsAffected < 128
					return removed.Error
				}); err != nil {
					return err
				}
				if done {
					return tx.Model(&current).Update("changed", false).Error
				}
				return nil
			})
		})
		if err != nil || done {
			return err
		}
		if err := archiveIOPause(ctx); err != nil {
			return err
		}
	}
}
