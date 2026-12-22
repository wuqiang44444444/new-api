package model

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gorm.io/gorm"
)

const MonthArchiveTaskType = "month_archive"

type archiveLeaseKey struct{}
type archiveLease struct{ task, runner string }

func MonthArchivePath() string { return os.Getenv("MONTH_ARCHIVE_PATH") }

// Never overwrite the live file on restore. Check every pinned month before
// installing the recovered file, including both independent datasets.
func RestoreMonthArchive(ctx context.Context, pg *gorm.DB, backup, destination string) error {
	if !filepath.IsAbs(destination) || destination == backup {
		return errArchiveIntegrity
	}
	if _, err := os.Lstat(destination); !os.IsNotExist(err) {
		return errArchiveIntegrity
	}
	var routes []monthArchiveRoute
	if err := pg.WithContext(ctx).Where("state IN ?", []string{"detached", "released"}).Find(&routes).Error; err != nil {
		return err
	}
	if len(routes) == 0 || !completeArchiveRounds(routes) {
		return errArchiveIntegrity
	}
	dir, err := os.MkdirTemp(filepath.Dir(destination), ".restore-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	temp := filepath.Join(dir, "restored.sqlite")
	info, err := os.Lstat(backup)
	if err != nil {
		return err
	}
	if info.IsDir() {
		if err := restoreArchiveParts(ctx, backup, temp, routes); err != nil {
			return err
		}
	} else if err := BackupMonthArchive(ctx, backup, temp); err != nil {
		return err
	}
	// Verify the assembled file before publishing it. Also bind
	// the recovered receipts to the authority in PostgreSQL before install.
	restored, closeRestored, err := openMonthArchive(temp, false)
	if err != nil {
		return err
	}
	defer closeRestored()
	for i, r := range routes {
		if r.Changed {
			return errArchiveIntegrity
		}
		if info.IsDir() {
			if err := verifyArchiveFile(ctx, temp, r.ArchiveReceipt, i == 0); err != nil {
				return err
			}
		}
		var actual ArchiveReceipt
		if err := restored.WithContext(ctx).Where("month=? AND dataset=?", r.Month, r.Dataset).Take(&actual).Error; err != nil || actual != r.ArchiveReceipt {
			return errArchiveIntegrity
		}
	}
	return os.Link(temp, destination)
}

// Detachment is final. Keep the original relation and its write guards.
// A new leaf for the same month has a different OID on every supplement.
func transitionArchiveMonth(ctx context.Context, pg *gorm.DB, r monthArchiveRoute) error {
	parent, leaf, err := archivePartition(r.Dataset, r.Month)
	if err != nil {
		return err
	}
	retained := fmt.Sprintf("%s_sealed_%d", leaf, r.SourceOID)
	end, _ := archiveWindow(r.Month, r.Dataset)
	return executeDailyReportBatch(ctx, func(batch context.Context) error {
		return pg.WithContext(batch).Transaction(func(tx *gorm.DB) error {
			for _, q := range []string{"SET LOCAL search_path=public", "SET LOCAL lock_timeout='20ms'", "SET LOCAL statement_timeout='250ms'"} {
				if err := tx.Exec(q).Error; err != nil {
					return err
				}
			}
			if lease, ok := ctx.Value(archiveLeaseKey{}).(archiveLease); ok {
				var lock SystemTaskLock
				if err := lockForUpdate(tx).Where("type=? AND task_id=? AND locked_by=? AND locked_until>=?", MonthArchiveTaskType, lease.task, lease.runner, time.Now().Unix()).Take(&lock).Error; err != nil {
					return ErrSystemTaskLockLost
				}
				var peers int64
				if err := tx.Model(&SystemInstance{}).Where("last_seen_at>=?", time.Now().Unix()-SystemInstanceStaleAfterSeconds).Count(&peers).Error; err != nil {
					return err
				}
				if peers > 1 {
					return errArchiveIntegrity
				}
			}
			var current monthArchiveRoute
			if err := lockForUpdate(tx).Where("dataset=? AND month=?", r.Dataset, r.Month).Take(&current).Error; err != nil {
				return err
			}
			if current.State != r.State || current.SourceOID != r.SourceOID || current.Changed {
				return errArchiveIntegrity
			}
			if r.State != "copying" {
				return errArchiveIntegrity
			}
			if r.Dataset == "billing" {
				var ok bool
				if err := tx.Raw(`SELECT NOT EXISTS(SELECT FROM daily_report_stages) AND NOT EXISTS(SELECT FROM billing_report_generations WHERE month_start=? AND published IS NOT TRUE)
                AND (SELECT count(*) FROM billing_report_heads h JOIN billing_report_generations g ON g.id=h.generation AND g.start=h.start
                WHERE h.start>=? AND h.start<? AND g.published AND NOT g.incomplete)=?`, r.Month, r.Month, end, (end-r.Month)/86400).Scan(&ok).Error; err != nil {
					return err
				}
				if !ok {
					return errArchiveIntegrity
				}
			}
			if err := tx.Exec("LOCK TABLE ONLY " + parent + " IN ACCESS EXCLUSIVE MODE NOWAIT").Error; err != nil {
				return err
			}
			if err := tx.Exec("LOCK TABLE " + leaf + " IN ACCESS EXCLUSIVE MODE NOWAIT").Error; err != nil {
				return err
			}
			if archiveDataset(r.Dataset) == "logs" {
				if err := tx.Exec("LOCK TABLE logs_month_fallback IN ACCESS EXCLUSIVE MODE NOWAIT").Error; err != nil {
					return err
				}
			}
			var valid bool
			if err := tx.Raw(`SELECT c.oid=? AND `+archiveGuardsSQL+` FROM pg_class c WHERE c.oid=?::regclass`, r.SourceOID, leaf).Scan(&valid).Error; err != nil {
				return err
			}
			if !valid {
				return errArchiveIntegrity
			}
			for _, q := range []string{
				"ALTER TABLE " + parent + " DETACH PARTITION " + leaf,
				"ALTER TABLE " + leaf + " RENAME TO " + retained,
				fmt.Sprintf("CREATE TABLE %s PARTITION OF %s FOR VALUES FROM (%d) TO (%d)", leaf, parent, r.Month, end),
			} {
				if err := tx.Exec(q).Error; err != nil {
					return err
				}
			}
			r.State = "detached"
			r.DetachedAt = time.Now().Unix()
			r.RetryAfter = 0
			return tx.Model(&current).Select("*").Updates(&r).Error
		})
	})
}

// Compare only catalog rows. A restored database may have lost the last
// published route, which a continuity check within PostgreSQL cannot detect.
func checkLogArchiveCatalog(pg *gorm.DB, path string) error {
	var routes []monthArchiveRoute
	var installed bool
	if err := pg.Raw("SELECT to_regclass('public.month_archive_routes') IS NOT NULL").Scan(&installed).Error; err != nil {
		return err
	}
	if installed {
		if err := archiveRouteScope(pg, "logs").Find(&routes).Error; err != nil {
			return err
		}
	}
	type key struct {
		month   int64
		dataset string
	}
	receipts := map[key]ArchiveReceipt{}
	if _, err := os.Lstat(path); path != "" && !os.IsNotExist(err) {
		cold, closeDB, err := openMonthArchive(path, false)
		if err != nil {
			return err
		}
		defer closeDB()
		var saved []ArchiveReceipt
		if err := archiveRouteScope(cold.WithContext(pg.Statement.Context), "logs").Find(&saved).Error; err != nil {
			return err
		}
		for _, a := range saved {
			receipts[key{a.Month, a.Dataset}] = a
		}
	}
	var live []monthArchiveRoute
	for _, r := range routes {
		k := key{r.Month, r.Dataset}
		if r.State != "copying" {
			if (r.State != "detached" && r.State != "released") || r.Changed || receipts[k] != r.ArchiveReceipt {
				return errArchiveIntegrity
			}
			live = append(live, r)
		}
		delete(receipts, k)
	}
	if len(receipts) > 0 || !completeArchiveRounds(live) {
		return errArchiveIntegrity
	}
	return nil
}

func advanceArchiveMonth(ctx context.Context, pg *gorm.DB, path string, month int64, dataset string) error {
	_, _, err := archivePartition(dataset, month)
	if err != nil {
		return err
	}
	pg = pg.WithContext(ctx)
	var live []monthArchiveRoute
	if err := pg.Where("state IN ?", []string{"detached", "released"}).Find(&live).Error; err != nil {
		return err
	}
	// Check catalog continuity without rescanning every archived payload.
	if len(live) > 0 {
		if !completeArchiveRounds(live) {
			return errArchiveIntegrity
		}
		if err := ensureArchiveParts(ctx, path, live); err != nil {
			return err
		}
		cold, closeDB, err := openMonthArchive(path, false)
		if err != nil {
			return err
		}
		defer closeDB()
		for _, v := range live {
			var receipt ArchiveReceipt
			if v.Changed || cold.WithContext(ctx).Where("dataset=? AND month=?", v.Dataset, v.Month).Take(&receipt).Error != nil || receipt != v.ArchiveReceipt {
				return errArchiveIntegrity
			}
		}
	}
	var found []monthArchiveRoute
	if err := pg.Where("dataset=? AND month=?", dataset, month).Find(&found).Error; err != nil {
		return err
	}
	r := monthArchiveRoute{ArchiveReceipt: ArchiveReceipt{Month: month, Dataset: dataset}}
	if len(found) == 0 {
		// Only a pre-existing copying route may own staged rows.
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			cold, closeDB, err := openMonthArchive(path, false)
			if err != nil {
				return err
			}
			var occupied bool
			err = cold.WithContext(ctx).Raw("SELECT EXISTS(SELECT 1 FROM archive_entries WHERE month=? AND dataset=?) OR EXISTS(SELECT 1 FROM archive_receipts WHERE month=? AND dataset=?)", month, dataset, month, dataset).Scan(&occupied).Error
			closeDB()
			if err != nil || occupied {
				return errArchiveIntegrity
			}
		}
		if err := executeDailyReportBatch(ctx, func(batch context.Context) error {
			return pg.WithContext(batch).Transaction(func(tx *gorm.DB) error { return markArchiveSource(tx, &r) })
		}); err != nil {
			return err
		}
	} else {
		r = found[0]
	}
	if r.Changed {
		if r.State != "copying" {
			return errArchiveIntegrity
		}
		// This version was never published. Invalidate only its private
		// pages. Clear the marker before the new source scan, not afterwards.
		if err := discardDirtyArchive(ctx, pg, path, r); err != nil {
			return err
		}
		r.Changed = false
	}
	switch r.State {
	case "copying":
		a, err := stageArchiveMonth(ctx, pg, path, r)
		if err != nil {
			return err
		}
		r.ArchiveReceipt = a
	case "detached":
		if err := verifyArchiveRead(ctx, pg, path, r); err != nil {
			return err
		}
		if archiveDataset(dataset) == "logs" {
			return verifyArchiveDeliveries(ctx, pg, path, r)
		}
		return nil
	case "released":
		return nil
	default:
		return errArchiveIntegrity
	}
	if err := reconcileArchiveSource(ctx, pg, r); err != nil {
		return err
	}
	if archiveDataset(dataset) == "logs" {
		if err := verifyArchiveDeliveries(ctx, pg, path, r); err != nil {
			return err
		}
	}
	if err := archiveBackup(ctx, path, r.ArchiveReceipt); err != nil {
		return err
	}
	if !archiveReceiptReady(path, r.ArchiveReceipt) {
		return errArchiveIntegrity
	}
	return transitionArchiveMonth(ctx, pg, r)
}

// Run at most one due month per dataset per pass. Never fabricate a
// historical month by moving the clock or treating an empty leaf as usage.
func MaintainMonthArchives(ctx context.Context, path, task, runner string) error {
	if task == "" || runner == "" {
		return ErrSystemTaskLockLost
	}
	ctx = context.WithValue(ctx, archiveLeaseKey{}, archiveLease{task, runner})
	db := usageReportMainDB(ctx)
	if db != usageReportLogDB(ctx) || db.Dialector.Name() != "postgres" || path == "" {
		return nil
	}
	if !filepath.IsAbs(path) {
		return errArchiveIntegrity
	}
	db = db.WithContext(ctx)
	if ok, err := managedLogParent(db); err != nil || !ok {
		return err
	}
	if err := checkLogArchiveCatalog(db, path); err != nil {
		return err
	}
	if !db.Migrator().HasTable(&monthArchiveRoute{}) {
		if err := db.AutoMigrate(&monthArchiveRoute{}); err != nil {
			return err
		}
	} else {
		// Older GORM naming split OID into o_id while the write trigger
		// expected source_oid. Rename in place without losing physical identity.
		if !db.Migrator().HasColumn(&monthArchiveRoute{}, "SourceOID") {
			if err := db.Transaction(func(tx *gorm.DB) error {
				if err := tx.Exec("SET LOCAL lock_timeout='20ms'").Error; err != nil {
					return err
				}
				return tx.Exec("ALTER TABLE public.month_archive_routes RENAME COLUMN source_o_id TO source_oid").Error
			}); err != nil {
				return err
			}
		}
		for _, field := range []string{"DetachedAt", "RetryAfter"} {
			if !db.Migrator().HasColumn(&monthArchiveRoute{}, field) {
				if err := db.Migrator().AddColumn(&monthArchiveRoute{}, field); err != nil {
					return err
				}
			}
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	var live []monthArchiveRoute
	if err := archiveRouteScope(db, "logs").Where("state IN ?", []string{"detached", "released"}).Find(&live).Error; err != nil {
		return err
	}
	if !completeArchiveRounds(live) && len(live) > 0 {
		return errArchiveIntegrity
	}
	if err := ensureArchiveParts(ctx, path, live); err != nil {
		return err
	}
	return nextArchiveMonth(ctx, db, path, "logs")
}

// Query only the two fixed namespaces. The same predicate is used by
// scheduling and readers so an in-progress supplement never hides the base.
func archiveRouteScope(db *gorm.DB, dataset string) *gorm.DB {
	if dataset == "logs" {
		return db.Where("(dataset='logs' OR dataset LIKE 'logs.%')")
	}
	return db.Where("dataset=?", dataset)
}

func nextArchiveMonth(ctx context.Context, db *gorm.DB, path, dataset string) error {
	var pending []monthArchiveRoute
	if err := archiveRouteScope(db, dataset).Where("state='copying' AND coalesce(retry_after,0)<=?", time.Now().Unix()).Order("COALESCE(retry_after,0),month").Limit(1).Find(&pending).Error; err != nil {
		return err
	}
	if len(pending) > 0 && pending[0].RetryAfter == 0 {
		return attemptArchiveMonth(ctx, db, path, pending[0].Month, pending[0].Dataset)
	}
	parent, prefix := "logs", "logs_month_"
	if dataset == "billing" {
		parent, prefix = "billing_report_lines", "billing_lines_"
	}
	var parts []string
	if err := db.Raw("SELECT relname FROM pg_inherits JOIN pg_class ON oid=inhrelid WHERE inhparent=?::regclass ORDER BY relname", parent).Scan(&parts).Error; err != nil {
		return err
	}
	for _, leaf := range parts {
		at, err := time.ParseInLocation("200601", strings.TrimPrefix(leaf, prefix), UsageAnalyticsZone())
		if err != nil || leaf != prefix+at.Format("200601") {
			continue
		}
		if _, err := archiveWindow(at.Unix(), dataset); err != nil {
			continue
		}
		var due bool
		if err := db.Raw("SELECT EXISTS(SELECT FROM public." + leaf + ")").Scan(&due).Error; err != nil {
			return err
		}
		if !due {
			continue
		}
		var rounds []monthArchiveRoute
		if err := archiveRouteScope(db, dataset).Where("month=?", at.Unix()).Find(&rounds).Error; err != nil {
			return err
		}
		if len(rounds) == 0 {
			return attemptArchiveMonth(ctx, db, path, at.Unix(), dataset)
		}
		if dataset != "logs" {
			continue
		}
		ready := true
		for _, r := range rounds {
			ready = ready && (r.State == "detached" || r.State == "released") && !r.Changed
		}
		if ready {
			if !completeArchiveRounds(rounds) {
				return errArchiveIntegrity
			}
			key := fmt.Sprintf("logs.%d", len(rounds))
			return attemptArchiveMonth(ctx, db, path, at.Unix(), key)
		}
	}
	if len(pending) > 0 {
		return attemptArchiveMonth(ctx, db, path, pending[0].Month, pending[0].Dataset)
	}
	return nil
}

// A protected or inconsistent source must not starve the following months.
// File-wide failures still block all publication via the live receipt checks.
func attemptArchiveMonth(ctx context.Context, db *gorm.DB, path string, month int64, dataset string) error {
	err := advanceArchiveMonth(ctx, db, path, month, dataset)
	if !errors.Is(err, errArchiveIntegrity) {
		return err
	}
	delay := db.Model(&monthArchiveRoute{}).Where("dataset=? AND month=? AND state='copying'", dataset, month).
		Update("retry_after", time.Now().Add(24*time.Hour).Unix())
	return errors.Join(err, delay.Error)
}
