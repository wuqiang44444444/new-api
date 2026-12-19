package model

import (
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"gorm.io/gorm"
)

// Only the PostgreSQL catalog may name a part. Never glob a directory
// during recovery: it can also contain unpublished or superseded copies.
func archivePartPath(dir string, a ArchiveReceipt) (string, error) {
	digest, err := hex.DecodeString(a.Digest)
	if err != nil || len(digest) != 32 || a.Month <= 0 || naturalMonthStartAt(a.Month) != a.Month ||
		(archiveDataset(a.Dataset) != "logs" && a.Dataset != "billing") || !filepath.IsAbs(dir) {
		return "", errArchiveIntegrity
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return "", errArchiveIntegrity
	}
	name := fmt.Sprintf("%s.%s.%s.sqlite", time.Unix(a.Month, 0).In(UsageAnalyticsZone()).Format("200601"), a.Dataset, a.Digest)
	return filepath.Join(dir, name), nil
}

// Copy just one immutable receipt. A bounded keyset read releases the source
// cursor before waiting for admission or writing the private destination.
func copyArchiveReceipt(ctx context.Context, src, dst *gorm.DB, a ArchiveReceipt) error {
	var saved ArchiveReceipt
	if err := src.WithContext(ctx).Where("dataset=? AND month=?", a.Dataset, a.Month).Take(&saved).Error; err != nil || saved != a {
		return errArchiveIntegrity
	}
	const limit = 128
	var seq int64
	for {
		if err := archiveIOPause(ctx); err != nil {
			return err
		}
		var rows []archiveEntry
		if err := src.WithContext(ctx).Where("month=? AND dataset=? AND sequence>?", a.Month, a.Dataset, seq).Order("sequence").Limit(limit).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			break
		}
		for _, row := range rows {
			seq++
			if row.Sequence != seq || seq > a.Entries {
				return errArchiveIntegrity
			}
		}
		if err := dst.WithContext(ctx).CreateInBatches(rows, 64).Error; err != nil {
			return err
		}
	}
	if seq != a.Entries {
		return errArchiveIntegrity
	}
	return dst.WithContext(ctx).Create(&saved).Error
}

// A legacy installation can have only cumulative backups. Fill a missing
// part from its pinned receipt before allowing any further cutover. Bound
// the upgrade work to one receipt per pass, including idle months.
func ensureArchiveParts(ctx context.Context, path string, live []monthArchiveRoute) error {
	if len(live) == 0 {
		return nil
	}
	dir := path + ".parts"
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	var repaired bool
	for _, r := range live {
		if r.Changed {
			return errArchiveIntegrity
		}
		part, err := archivePartPath(dir, r.ArchiveReceipt)
		if err != nil {
			return err
		}
		if _, err = os.Lstat(part); os.IsNotExist(err) {
			if repaired {
				return ErrDailyReportResourcePressure
			}
			if err = archiveBackup(ctx, path, r.ArchiveReceipt); err != nil {
				return err
			}
			repaired = true
		} else if err != nil {
			return err
		} else if err = checkArchivePart(ctx, path, part, r.ArchiveReceipt); err != nil {
			return err
		}
	}
	return nil
}

// The new receipt is verified before its source is detached.
// Check the identity and catalog of the other immutable parts without
// reading their payloads on every pass.
func checkArchivePart(ctx context.Context, path, part string, a ArchiveReceipt) error {
	primary, err := os.Lstat(path)
	if err != nil {
		return err
	}
	info, err := os.Lstat(part)
	if err != nil || os.SameFile(primary, info) {
		return errArchiveIntegrity
	}
	db, closeDB, err := openMonthArchive(part, false)
	if err != nil {
		return err
	}
	defer closeDB()
	var saved []ArchiveReceipt
	if err = db.WithContext(ctx).Limit(2).Find(&saved).Error; err != nil || len(saved) != 1 || saved[0] != a {
		return errArchiveIntegrity
	}
	return nil
}

func archiveBackup(ctx context.Context, path string, a ArchiveReceipt) error {
	dir := path + ".parts"
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	part, err := archivePartPath(dir, a)
	if err != nil {
		return err
	}
	if _, err = os.Lstat(part); err == nil {
		if err := checkArchivePart(ctx, path, part, a); err != nil {
			return err
		}
		return VerifyArchiveMonth(ctx, part, a)
	} else if !os.IsNotExist(err) {
		return err
	}
	tmp, err := os.MkdirTemp(dir, ".pending-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	file := filepath.Join(tmp, "part.sqlite")
	src, closeSrc, err := openMonthArchive(path, false)
	if err != nil {
		return err
	}
	defer closeSrc()
	dst, closeDst, err := openMonthArchive(file, true)
	if err != nil {
		return err
	}
	err = copyArchiveReceipt(ctx, src, dst, a)
	closeDst()
	if err != nil {
		return err
	}
	if err = VerifyArchiveMonth(ctx, file, a); err != nil {
		return err
	}
	if err = os.Link(file, part); err != nil {
		return err
	}
	folder, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer folder.Close()
	return folder.Sync()
}

func restoreArchiveParts(ctx context.Context, dir, dest string, routes []monthArchiveRoute) error {
	dst, closeDst, err := openMonthArchive(dest, true)
	if err != nil {
		return err
	}
	defer closeDst()
	for _, route := range routes {
		a := route.ArchiveReceipt
		if route.Changed {
			return errArchiveIntegrity
		}
		part, err := archivePartPath(dir, a)
		if err != nil {
			return err
		}
		if err = VerifyArchiveMonth(ctx, part, a); err != nil {
			return err
		}
		src, closeSrc, err := openMonthArchive(part, false)
		if err != nil {
			return err
		}
		err = copyArchiveReceipt(ctx, src, dst, a)
		closeSrc()
		if err != nil {
			return err
		}
	}
	return nil
}

// Inventory is a metadata sample, never permission to drop a PostgreSQL leaf.
type ArchiveInventory struct {
	Copying, Detached, Released, Deferred, MissingParts int
	OldestPendingMonth, QueryBytes, PartBytes           int64
}

func InspectArchiveInventory(ctx context.Context, db *gorm.DB, path string) (ArchiveInventory, error) {
	var out ArchiveInventory
	if db == nil {
		db = usageReportMainDB(ctx)
	}
	if !db.Migrator().HasTable(&monthArchiveRoute{}) {
		return out, nil
	}
	var routes []monthArchiveRoute
	if err := db.WithContext(ctx).Find(&routes).Error; err != nil {
		return out, err
	}
	if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
		out.QueryBytes = info.Size()
	}
	for _, r := range routes {
		if r.State == "copying" && r.RetryAfter > time.Now().Unix() {
			out.Deferred++
		}
		if r.State == "copying" && (out.OldestPendingMonth == 0 || r.Month < out.OldestPendingMonth) {
			out.OldestPendingMonth = r.Month
		}
		switch r.State {
		case "copying":
			out.Copying++
			continue
		case "detached":
			out.Detached++
		case "released":
			out.Released++
		default:
			return out, errArchiveIntegrity
		}
		part, err := archivePartPath(path+".parts", r.ArchiveReceipt)
		if err != nil {
			out.MissingParts++
			continue
		}
		info, err := os.Lstat(part)
		if err != nil || !info.Mode().IsRegular() {
			out.MissingParts++
			continue
		}
		out.PartBytes += info.Size()
	}
	return out, nil
}
