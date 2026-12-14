package model

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// ArchiveReceipt describes a verified copy, never permission to remove the
// originals. Log and report months have independent coverage and digests.
type ArchiveReceipt struct {
	Month                                             int64  `gorm:"primaryKey;autoIncrement:false"`
	Dataset                                           string `gorm:"primaryKey"`
	Format                                            int
	Entries, Events, FirstAt, LastAt, Debits, Refunds int64
	Digest                                            string
}

type archiveEntry struct {
	TaskEvent *string
	Month     int64  `gorm:"primaryKey;autoIncrement:false"`
	Dataset   string `gorm:"primaryKey"`
	Sequence  int64  `gorm:"primaryKey;autoIncrement:false"`
	Kind      string
	SourceID  int64
	UserID    int   `gorm:"index:idx_archive_scope,priority:1"`
	TokenID   int   `gorm:"index:idx_archive_scope,priority:2"`
	CreatedAt int64 `gorm:"autoCreateTime:false;index:idx_archive_scope,priority:3"`
	Payload   []byte
}

func openMonthArchive(path string, write bool) (*gorm.DB, func(), error) {
	if !filepath.IsAbs(path) {
		return nil, nil, errArchiveIntegrity
	}
	fresh := false
	if write {
		file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err == nil {
			fresh = true
			if err = file.Close(); err != nil {
				return nil, nil, err
			}
		} else if !errors.Is(err, os.ErrExist) {
			return nil, nil, err
		}
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, nil, errArchiveIntegrity
	}
	mode := "ro"
	if write {
		mode = "rw"
	}
	target := url.URL{Scheme: "file", Path: path, RawQuery: "mode=" + mode}
	db, err := gorm.Open(sqlite.Open(target.String()), &gorm.Config{Logger: logger.Discard, DisableAutomaticPing: true})
	if err != nil {
		return nil, nil, errArchiveIntegrity
	}
	pool, err := db.DB()
	if err != nil {
		return nil, nil, errArchiveIntegrity
	}
	pool.SetMaxOpenConns(1)
	closeDB := func() { _ = pool.Close() }
	if fresh {
		err = db.Transaction(func(tx *gorm.DB) error {
			if err := tx.AutoMigrate(&ArchiveReceipt{}, &archiveEntry{}); err != nil {
				return err
			}
			if err := tx.Exec("CREATE INDEX archive_event_source ON archive_entries(dataset,source_id,month)").Error; err != nil {
				return err
			}
			if err := tx.Exec("CREATE UNIQUE INDEX archive_delivery ON archive_entries(task_event) WHERE task_event IS NOT NULL").Error; err != nil {
				return err
			}
			if err := tx.Exec("CREATE UNIQUE INDEX archive_log_source ON archive_entries(source_id) WHERE kind='log'").Error; err != nil {
				return err
			}
			return tx.Exec("PRAGMA application_id=1497842241").Error
		})
	}
	var marker int
	if err != nil || db.Raw("PRAGMA application_id").Scan(&marker).Error != nil || marker != 1497842241 {
		closeDB()
		return nil, nil, errArchiveIntegrity
	}
	if write && !fresh {
		if !db.Migrator().HasColumn(&archiveEntry{}, "TaskEvent") {
			if err := db.Migrator().AddColumn(&archiveEntry{}, "TaskEvent"); err != nil {
				closeDB()
				return nil, nil, err
			}
		}
		if err := db.Exec("CREATE UNIQUE INDEX IF NOT EXISTS archive_delivery ON archive_entries(task_event) WHERE task_event IS NOT NULL").Error; err != nil {
			closeDB()
			return nil, nil, err
		}
	}
	return db, closeDB, nil
}

// Each subsequent log seal has its own immutable receipt in the same
// archive. Never edit an earlier receipt or expose an unfinished round.
var logSupplement = regexp.MustCompile(`^logs[.][1-9][0-9]{0,17}$`)

func archiveDataset(key string) string {
	if logSupplement.MatchString(key) {
		return "logs"
	}
	return key
}

func archiveWindow(month int64, dataset string) (int64, error) {
	if month <= 0 || naturalMonthStartAt(month) != month || (archiveDataset(dataset) != "logs" && dataset != "billing") {
		return 0, errArchiveIntegrity
	}
	now := time.Now().In(UsageAnalyticsZone())
	limit := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location()).AddDate(0, -3, 0)
	end := time.Unix(month, 0).In(now.Location()).AddDate(0, 1, 0)
	if end.After(limit) {
		return 0, errArchiveIntegrity
	}
	return end.Unix(), nil
}

// CopyArchiveMonth reads one repeatable snapshot. A failed source read,
// duplicate ID or mismatched readback rolls back all visibility in SQLite.
func CopyArchiveMonth(ctx context.Context, source *gorm.DB, path string, month int64, dataset string) (ArchiveReceipt, error) {
	end, err := archiveWindow(month, dataset)
	if err != nil || source == nil || dataset != archiveDataset(dataset) {
		return ArchiveReceipt{}, errArchiveIntegrity
	}
	db, closeDB, err := openMonthArchive(path, true)
	if err != nil {
		return ArchiveReceipt{}, err
	}
	defer closeDB()
	codec, err := newBillingDetailCodec()
	if err != nil {
		return ArchiveReceipt{}, err
	}
	defer codec.close()
	opts := &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}
	if source.Dialector.Name() == "sqlite" {
		opts = &sql.TxOptions{Isolation: sql.LevelSerializable}
	}
	var receipt ArchiveReceipt
	err = source.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(src *gorm.DB) error {
		return db.WithContext(ctx).Transaction(func(dst *gorm.DB) error {
			receipt = ArchiveReceipt{Month: month, Dataset: dataset, Format: 1}
			if err := dst.Create(&receipt).Error; err != nil {
				return err
			}
			buffer := archiveMonthWriter{db: dst, receipt: &receipt, codec: codec, digest: sha256.New()}
			if dataset == "logs" {
				if err := buffer.copyLogs(src, end); err != nil {
					return err
				}
			} else if err := buffer.copyBilling(src, end); err != nil {
				return err
			}
			if err := buffer.flush(); err != nil {
				return err
			}
			if receipt.Entries == 0 {
				return errArchiveIntegrity
			}
			receipt.Digest = fmt.Sprintf("%x", buffer.digest.Sum(nil))
			if err := dst.Model(&receipt).Select("*").Updates(&receipt).Error; err != nil {
				return err
			}
			return verifyArchiveCopy(dst, receipt, codec)
		})
	}, opts)
	if err != nil {
		return ArchiveReceipt{}, err
	}
	return receipt, nil
}

type archiveMonthWriter struct {
	db      *gorm.DB
	receipt *ArchiveReceipt
	codec   *billingDetailCodec
	digest  hash.Hash
	rows    []archiveEntry
	bytes   int
}

func (w *archiveMonthWriter) flush() error {
	if len(w.rows) == 0 {
		return nil
	}
	if w.db != nil {
		if err := w.db.Create(&w.rows).Error; err != nil {
			return err
		}
	}
	w.rows = nil
	w.bytes = 0
	return nil
}

func (w *archiveMonthWriter) append(row archiveEntry) error {
	row.Dataset, row.Month, row.Sequence = w.receipt.Dataset, w.receipt.Month, w.receipt.Entries+1
	if err := w.receipt.observe(row, w.digest, w.codec); err != nil {
		return err
	}
	w.rows = append(w.rows, row)
	w.bytes += len(row.Payload)
	if len(w.rows) >= 64 || w.bytes >= 512*1024 {
		return w.flush()
	}
	return nil
}

func (r *ArchiveReceipt) observe(row archiveEntry, h hash.Hash, c *billingDetailCodec) error {
	if row.Sequence != r.Entries+1 || row.Month != r.Month || row.Dataset != r.Dataset || len(row.Payload) == 0 {
		return errArchiveIntegrity
	}
	raw, err := common.Marshal([]any{row.Month, row.Dataset, row.Sequence, row.Kind, row.SourceID, row.UserID, row.TokenID, row.CreatedAt})
	if err != nil {
		return err
	}
	h.Write(raw)
	var size [8]byte
	binary.BigEndian.PutUint64(size[:], uint64(len(row.Payload)))
	h.Write(size[:])
	h.Write(row.Payload)
	r.Entries++
	var amount int64
	switch row.Kind {
	case "log":
		var l Log
		if common.Unmarshal(row.Payload, &l) != nil || !row.matches(int64(l.Id), l.UserId, l.TokenId, l.CreatedAt) || archiveDataset(r.Dataset) != "logs" {
			return errArchiveIntegrity
		}
		if r.Format == 2 {
			want := archiveTaskKey(l.RequestId)
			if (want == nil) != (row.TaskEvent == nil) || (want != nil && *want != *row.TaskEvent) {
				return errArchiveIntegrity
			}
		}
		if l.Type == LogTypeConsume || l.Type == LogTypeRefund {
			amount = int64(l.Quota)
			if l.Type == LogTypeRefund {
				amount = -amount
			}
		}
	case "line":
		var line billingReportLine
		if r.Format != 2 || r.Dataset != "billing" || common.Unmarshal(row.Payload, &line) != nil || line.Generation == "" || !row.matches(line.SourceID, line.UserID, line.TokenID, line.CreatedAt) {
			return errArchiveIntegrity
		}
		amount = line.CustomerCharge
	case "detail":
		var detail archivedBillingDetail
		if common.Unmarshal(row.Payload, &detail) != nil || !row.matches(detail.SourceID, detail.UserID, detail.TokenID, detail.CreatedAt) || r.Dataset != "billing" {
			return errArchiveIntegrity
		}
		if _, err := c.decode(detail); err != nil {
			return err
		}
		amount = detail.Charge
	default:
		if r.Dataset != "billing" {
			return errArchiveIntegrity
		}
		return nil
	}
	if naturalMonthStartAt(row.CreatedAt) != r.Month || row.SourceID <= 0 {
		return errArchiveIntegrity
	}
	r.Events++
	if r.Events == 1 || row.CreatedAt < r.FirstAt {
		r.FirstAt = row.CreatedAt
	}
	r.LastAt = max(r.LastAt, row.CreatedAt)
	if amount >= 0 {
		r.Debits += amount
	} else {
		r.Refunds -= amount
	}
	if r.Debits < 0 || r.Refunds < 0 {
		return errArchiveIntegrity
	}
	return nil
}

func (row archiveEntry) matches(id int64, user, token int, at int64) bool {
	return row.SourceID == id && row.CreatedAt == at && row.UserID == user && row.TokenID == token
}

func (w *archiveMonthWriter) copyLogs(src *gorm.DB, end int64) error {
	var logs []Log
	// A keyset scan by ID alone can otherwise skip a duplicate that falls on
	// the next page in an imported partition. Reject the entire candidate.
	var totals struct{ Total, DistinctIDs int64 }
	if err := src.Model(&Log{}).Select("COUNT(*) AS total, COUNT(DISTINCT id) AS distinct_ids").Where("created_at >= ? AND created_at < ?", w.receipt.Month, end).Scan(&totals).Error; err != nil {
		return err
	}
	if totals.Total != totals.DistinctIDs {
		return errArchiveIntegrity
	}
	err := src.Where("created_at >= ? AND created_at < ?", w.receipt.Month, end).FindInBatches(&logs, 128, func(_ *gorm.DB, _ int) error {
		for _, l := range logs {
			raw, err := common.Marshal(l)
			if err != nil {
				return err
			}
			var restored Log
			if common.Unmarshal(raw, &restored) != nil || restored != l {
				return errArchiveIntegrity
			}
			if err := w.append(archiveEntry{TaskEvent: archiveTaskKey(l.RequestId), Kind: "log", SourceID: int64(l.Id), UserID: l.UserId, TokenID: l.TokenId, CreatedAt: l.CreatedAt, Payload: raw}); err != nil {
				return err
			}
		}
		return nil
	}).Error
	if err != nil {
		return err
	}
	if w.receipt.Events != totals.Total {
		return errArchiveIntegrity
	}
	return nil
}

func (w *archiveMonthWriter) copyBilling(src *gorm.DB, end int64) error {
	month := w.receipt.Month
	monthly := src.Dialector.Name() == "postgres" && src.Migrator().HasColumn(&billingReportLine{}, "month_start")
	var heads []billingReportHead
	if err := src.Where("start >= ? AND start < ?", month, end).Order("start").Find(&heads).Error; err != nil {
		return err
	}
	if int64(len(heads)) != (end-month)/billingReportDaySeconds {
		return errArchiveIntegrity
	}
	for i, head := range heads {
		if head.Start != month+int64(i)*billingReportDaySeconds {
			return errArchiveIntegrity
		}
		var generation billingReportGeneration
		if err := src.Where("id = ? AND start = ? AND published = ?", head.Generation, head.Start, true).Take(&generation).Error; err != nil {
			return err
		}
		for _, part := range []struct {
			kind  string
			query *gorm.DB
		}{
			{"head", src.Model(&billingReportHead{}).Where("start = ?", head.Start)},
			{"generation", src.Model(&billingReportGeneration{}).Where("id = ?", head.Generation)},
			{"customer", src.Model(&billingReportCustomerDay{}).Where("generation = ?", head.Generation).Order("user_id")},
			{"upstream", src.Model(&billingReportUpstreamDay{}).Where("generation = ?", head.Generation).Order("channel_id")},
			{"payload", src.Model(&dailyReportPayloadPart{}).Where("generation = ?", head.Generation).Order("kind, scope_id, part")},
		} {
			if err := w.copyMetadata(part.kind, part.query); err != nil {
				return err
			}
		}
		before := w.receipt.Events
		var cursor int64
		for {
			var lines []billingReportLine
			linesQuery := src
			if monthly {
				linesQuery = billingLinesForDay(src, head.Start)
			}
			if err := linesQuery.Where("generation = ? AND source_id > ?", head.Generation, cursor).Order("source_id").Limit(128).Find(&lines).Error; err != nil {
				return err
			}
			for _, line := range lines {
				if line.CreatedAt < head.Start || line.CreatedAt >= head.Start+billingReportDaySeconds {
					return errArchiveIntegrity
				}
				detail, err := w.codec.encode(line)
				if err != nil {
					return err
				}
				restored, err := w.codec.decode(detail)
				if err != nil || restored != line {
					return errArchiveIntegrity
				}
				raw, err := common.Marshal(detail)
				if err != nil {
					return err
				}
				if err := w.append(archiveEntry{Kind: "detail", SourceID: line.SourceID, UserID: line.UserID, TokenID: line.TokenID, CreatedAt: line.CreatedAt, Payload: raw}); err != nil {
					return err
				}
				cursor = line.SourceID
			}
			if len(lines) < 128 {
				break
			}
		}
		if w.receipt.Events-before != generation.Rows {
			return errArchiveIntegrity
		}
	}
	confirmed := src.Model(&BillingStatementVersion{}).Select("id").Where("period_start = ? AND status = ?", month, BillingStatementVersionConfirmed)
	for _, part := range []struct {
		kind  string
		query *gorm.DB
	}{
		{"month", src.Model(&BillingStatementMonth{}).Where("period_start = ?", month).Order("id")},
		{"version", src.Model(&BillingStatementVersion{}).Where("id IN (?)", confirmed).Order("id")},
		{"frozen", src.Model(&BillingStatementVersionLine{}).Where("version_id IN (?)", confirmed).Order("version_id, sequence")},
		{"artifact", src.Model(&BillingStatementArtifact{}).Where("version_id IN (?) AND staged = ?", confirmed, false).Order("id")},
	} {
		if err := w.copyMetadata(part.kind, part.query); err != nil {
			return err
		}
	}
	return nil
}

// Read database columns rather than API JSON views, which intentionally omit
// frozen facts and internal references. These records never leave the archive.
func (w *archiveMonthWriter) copyMetadata(kind string, q *gorm.DB) error {
	rows, err := q.Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return err
	}
	for rows.Next() {
		values := make([]any, len(columns))
		ptrs := make([]any, len(columns))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		fields := make(map[string]any, len(columns))
		for i, column := range columns {
			if kind == "generation" && column == "month_start" {
				continue
			}
			fields[column] = values[i]
		}
		raw, err := common.Marshal(fields)
		if err != nil {
			return err
		}
		if err := w.append(archiveEntry{Kind: kind, Payload: raw}); err != nil {
			return err
		}
	}
	return rows.Err()
}

var activeArchiveChecks atomic.Int64

// An SQLite index check is one interruptible statement, with no page
// boundary at which it can pause and resume for periodic calibration.
func ArchiveStructureCheckActive() bool { return activeArchiveChecks.Load() > 0 }

func verifyArchiveCopy(db *gorm.DB, expected ArchiveReceipt, c *billingDetailCodec) error {
	if err := archiveIOPause(db.Statement.Context); err != nil {
		return err
	}
	// SQLite checks every index in one statement. Cancel the statement if
	// another admission sample cannot be obtained promptly. Never hold the
	// shared PostgreSQL execution slot throughout the SQLite scan.
	ctx, cancel := context.WithCancel(db.Statement.Context)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		activeArchiveChecks.Add(1)
		defer activeArchiveChecks.Add(-1)
		var check string
		if db.WithContext(ctx).Raw("PRAGMA integrity_check").Scan(&check).Error != nil || check != "ok" {
			done <- errArchiveIntegrity
			return
		}
		done <- nil
	}()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case err := <-done:
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				return err
			}
			return verifyArchiveReceipt(db, expected, c)
		case <-tick.C:
			probe, stop := context.WithTimeout(ctx, time.Second)
			err := archiveIOPause(probe)
			stop()
			if err != nil {
				cancel()
				<-done
				return ErrDailyReportResourcePressure
			}
		}
	}
}

func verifyArchiveReceipt(db *gorm.DB, expected ArchiveReceipt, c *billingDetailCodec) error {
	var receipt ArchiveReceipt
	if db.Where("dataset = ? AND month = ?", expected.Dataset, expected.Month).Take(&receipt).Error != nil || receipt != expected || (receipt.Format != 1 && receipt.Format != 2) || receipt.Entries <= 0 {
		return errArchiveIntegrity
	}
	actual := ArchiveReceipt{Month: expected.Month, Dataset: expected.Dataset, Format: expected.Format}
	h := sha256.New()
	// One ordered SQLite cursor per receipt. Retain only the current row
	// and check pressure even when validation has no PostgreSQL reads.
	fields := "month,dataset,sequence,kind,source_id,user_id,token_id,created_at,payload"
	if db.Migrator().HasColumn(&archiveEntry{}, "TaskEvent") {
		fields += ",task_event"
	} else {
		fields += ",NULL"
	}
	rows, err := db.Model(&archiveEntry{}).
		Select(fields).
		Where("dataset=? AND month=?", expected.Dataset, expected.Month).Order("sequence").Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	var e archiveEntry
	for rows.Next() {
		if err := rows.Scan(&e.Month, &e.Dataset, &e.Sequence, &e.Kind, &e.SourceID, &e.UserID, &e.TokenID, &e.CreatedAt, &e.Payload, &e.TaskEvent); err != nil {
			return err
		}
		if err := actual.observe(e, h, c); err != nil {
			return err
		}
		if actual.Entries%1024 == 0 && expected.Format == 2 {
			if err := archiveIOPause(db.Statement.Context); err != nil {
				return err
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	actual.Digest = fmt.Sprintf("%x", h.Sum(nil))
	if actual != expected {
		return errArchiveIntegrity
	}
	return nil
}

func VerifyArchiveMonth(ctx context.Context, path string, expected ArchiveReceipt) error {
	return verifyArchiveFile(ctx, path, expected, true)
}

func verifyArchiveFile(ctx context.Context, path string, expected ArchiveReceipt, structure bool) error {
	db, closeDB, err := openMonthArchive(path, false)
	if err != nil {
		return err
	}
	defer closeDB()
	codec, err := newBillingDetailCodec()
	if err != nil {
		return err
	}
	defer codec.close()
	verify := verifyArchiveReceipt
	if structure {
		verify = verifyArchiveCopy
	}
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error { return verify(tx, expected, codec) })
}

// BackupMonthArchive never overwrites an existing backup. A successful
// VACUUM is insufficient: reopen the independent file and verify every receipt.
func BackupMonthArchive(ctx context.Context, path, backup string) error {
	if !filepath.IsAbs(backup) {
		return errArchiveIntegrity
	}
	db, closeDB, err := openMonthArchive(path, false)
	if err != nil {
		return err
	}
	defer closeDB()
	var receipts []ArchiveReceipt
	if err := db.WithContext(ctx).Find(&receipts).Error; err != nil || len(receipts) == 0 {
		return errArchiveIntegrity
	}
	file, err := os.OpenFile(backup, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := db.WithContext(ctx).Exec("VACUUM INTO ?", backup).Error; err != nil {
		return err
	}
	restored, closeRestored, err := openMonthArchive(backup, false)
	if err != nil {
		return err
	}
	defer closeRestored()
	var copies int64
	if err := restored.WithContext(ctx).Model(&ArchiveReceipt{}).Count(&copies).Error; err != nil || copies != int64(len(receipts)) {
		return errArchiveIntegrity
	}
	codec, err := newBillingDetailCodec()
	if err != nil {
		return err
	}
	defer codec.close()
	// One structural check per independent file. Each dataset still gets
	// its own full ordered digest and amount reconciliation.
	for i, receipt := range receipts {
		verify := verifyArchiveReceipt
		if i == 0 {
			verify = verifyArchiveCopy
		}
		if err := verify(restored.WithContext(ctx), receipt, codec); err != nil {
			return err
		}
	}
	return nil
}

// Read an already pinned month for an authorized customer and exact app. This
// rehearsal path is independent of online detail authorization. Never fall back
// to an online-only response if any referenced file or entry is unavailable.
func previewArchivedLogPage(ctx context.Context, online *gorm.DB, path string, pinned []ArchiveReceipt, user, token int, before int64, limit int) ([]*Log, error) {
	if len(pinned) == 0 || len(pinned) > 12 || user <= 0 || token < 0 || limit <= 0 || limit > 100 || before < 0 {
		return nil, errArchiveIntegrity
	}
	db, closeDB, err := openMonthArchive(path, false)
	if err != nil {
		return nil, err
	}
	defer closeDB()
	codec, err := newBillingDetailCodec()
	if err != nil {
		return nil, err
	}
	defer codec.close()
	byID := make(map[int]*Log)
	err = db.WithContext(ctx).Transaction(func(cold *gorm.DB) error {
		for i, receipt := range pinned {
			if receipt.Dataset != "logs" || i > 0 && time.Unix(pinned[i-1].Month, 0).In(UsageAnalyticsZone()).AddDate(0, 1, 0).Unix() != receipt.Month {
				return errArchiveIntegrity
			}
			if err := verifyArchiveCopy(cold, receipt, codec); err != nil {
				return err
			}
			query := cold.Where("dataset = ? AND month = ? AND user_id = ? AND token_id = ?", "logs", receipt.Month, user, token)
			if before > 0 {
				query = query.Where("source_id < ?", before)
			}
			var entries []archiveEntry
			if err := query.Order("source_id DESC").Limit(limit).Find(&entries).Error; err != nil {
				return err
			}
			for _, entry := range entries {
				var l Log
				if common.Unmarshal(entry.Payload, &l) != nil || l.UserId != user || l.TokenId != token {
					return errArchiveIntegrity
				}
				byID[l.Id] = &l
			}
		}
		end := time.Unix(pinned[len(pinned)-1].Month, 0).In(UsageAnalyticsZone()).AddDate(0, 1, 0).Unix()
		query := online.WithContext(ctx).Where("created_at >= ? AND created_at < ? AND user_id = ? AND token_id = ?", pinned[0].Month, end, user, token)
		if before > 0 {
			query = query.Where("id < ?", before)
		}
		var latest []*Log
		if err := query.Order("id DESC").Limit(limit).Find(&latest).Error; err != nil {
			return err
		}
		for _, row := range latest {
			if old := byID[row.Id]; old != nil && *old != *row {
				return errArchiveIntegrity
			}
			byID[row.Id] = row
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	list := make([]*Log, 0, len(byID))
	for _, row := range byID {
		list = append(list, row)
	}
	slices.SortFunc(list, func(a, b *Log) int { return cmp.Compare(b.Id, a.Id) })
	list = list[:min(len(list), limit)]
	formatUserLogs(list, 0)
	return list, nil
}
