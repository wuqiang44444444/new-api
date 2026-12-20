package model

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type archiveCheck struct {
	receipt ArchiveReceipt
	file    os.FileInfo
}

var archiveChecks sync.Map
var archiveReaders = make(chan struct{}, 2)

// Installed at service initialization. Only the background worker may open
// verification scans. The request releases its PostgreSQL snapshot immediately.
var requestArchiveVerification func(string, []ArchiveReceipt)

func RegisterArchiveVerifier(start func(string, []ArchiveReceipt)) {
	requestArchiveVerification = start
}

func archiveReceiptReady(path string, a ArchiveReceipt) bool {
	cached, ok := archiveChecks.Load(path + "|" + a.Digest)
	if !ok {
		return false
	}
	check := cached.(archiveCheck)
	if check.receipt != a {
		return false
	}
	prior := check.file
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0077 == 0 && os.SameFile(prior, info) && prior.Size() == info.Size() && prior.ModTime() == info.ModTime()
}

// The ordered digest binds every row and its owner. Full SQLite structure
// checks run on the independent part, and on the assembled file at restore.
func checkArchiveFile(ctx context.Context, path string, a ArchiveReceipt) error {
	if archiveReceiptReady(path, a) {
		return nil
	}
	info, err := os.Lstat(path)
	if err != nil {
		return errArchiveIntegrity
	}
	if err := verifyArchiveFile(ctx, path, a, false); err != nil {
		return err
	}
	archiveChecks.Store(path+"|"+a.Digest, archiveCheck{receipt: a, file: info})
	if !archiveReceiptReady(path, a) {
		return errArchiveIntegrity
	}
	return nil
}

func VerifyArchiveReceipts(ctx context.Context, path string, receipts []ArchiveReceipt) error {
	for _, a := range receipts {
		if err := checkArchiveFile(ctx, path, a); err != nil {
			return err
		}
	}
	return nil
}

func archiveReadDB(ctx context.Context, db *gorm.DB, start, end int64, user int) (*gorm.DB, func(), error) {
	noop := func() {}
	pg := db.WithContext(ctx)
	if pg.Dialector.Name() != "postgres" || start >= time.Unix(naturalMonthStartAt(time.Now().Unix()), 0).In(UsageAnalyticsZone()).AddDate(0, -3, 0).Unix() {
		return pg, noop, nil
	}
	var installed bool
	if err := pg.Raw("SELECT to_regclass('public.month_archive_routes') IS NOT NULL").Scan(&installed).Error; err != nil || !installed {
		return pg, noop, err
	}
	// Hold the parent lock until an online-only read finishes. A catalog
	// probe outside this transaction could race a detach and lose a month.
	routesFor := func(q *gorm.DB) *gorm.DB {
		q = archiveRouteScope(q, "logs").Where("state IN ? AND month>=?", []string{"detached", "released"}, naturalMonthStartAt(max(start, 1)))
		if end > 0 {
			q = q.Where("month<=?", end)
		}
		return q
	}
	lockParent := func(tx *gorm.DB) error { return tx.Exec("SELECT 1 FROM ONLY public.logs LIMIT 0").Error }
	if _, inTx := pg.Statement.ConnPool.(gorm.TxCommitter); !inTx {
		probe := pg.Begin(&sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
		if probe.Error != nil {
			return nil, noop, probe.Error
		}
		if err := lockParent(probe); err != nil {
			probe.Rollback()
			return nil, noop, err
		}
		var hit []monthArchiveRoute
		if err := routesFor(probe).Select("month").Limit(1).Find(&hit).Error; err != nil {
			probe.Rollback()
			return nil, noop, err
		}
		if len(hit) == 0 {
			return probe, sync.OnceFunc(func() { probe.Rollback() }), nil
		}
		probe.Rollback()
	}
	// Mixed reads use at most two private sessions. Never occupy an API
	// connection while opening or validating a historical SQLite file.
	tx := pg
	closeTx := noop
	if _, inTx := pg.Statement.ConnPool.(gorm.TxCommitter); !inTx {
		var release = noop
		if d, ok := pg.Dialector.(postgresMigrationDialector); ok {
			select {
			case archiveReaders <- struct{}{}:
			default:
				return nil, noop, ErrDailyReportResourcePressure
			}
			private, err := gorm.Open(d, &gorm.Config{Logger: logger.Discard, DisableAutomaticPing: true})
			if err != nil {
				<-archiveReaders
				return nil, noop, errArchiveIntegrity
			}
			pool, err := private.DB()
			if err != nil {
				<-archiveReaders
				return nil, noop, errArchiveIntegrity
			}
			pool.SetMaxOpenConns(1)
			bounded, cancel := context.WithTimeout(ctx, 15*time.Second)
			pg = private.WithContext(bounded)
			release = func() { cancel(); _ = pool.Close(); <-archiveReaders }
		}
		tx = pg.Begin(&sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
		if tx.Error != nil {
			release()
			return nil, noop, tx.Error
		}
		closeTx = func() { tx.Rollback(); release() }
	}
	// Acquire the reader lock before the catalog snapshot. The NOWAIT switch
	// yields rather than stranding a reader between the two stores.
	if err := lockParent(tx); err != nil {
		closeTx()
		return nil, noop, err
	}
	var routes []monthArchiveRoute
	if err := routesFor(tx).Find(&routes).Error; err != nil {
		closeTx()
		return nil, noop, err
	}
	if len(routes) == 0 {
		return tx, sync.OnceFunc(closeTx), nil
	}
	cold, closeCold, err := openArchiveView(tx.Statement.Context, tx, MonthArchivePath(), routes, start, end, user)
	closeTx()
	if err != nil {
		return nil, noop, err
	}
	return cold.WithContext(ctx), sync.OnceFunc(closeCold), nil
}

type archiveLogScopeKey struct{}
type archiveLogScope struct {
	export           *CustomerExportBatchParams
	upper            bool
	filter           LogFilter
	sourceIDs        []int64
	taskEvents       []string
	sessionKeys      []string
	after            logPageCursor
	limit            int
	byID             bool
	preserveLogNulls bool
}

func archiveLogDB(ctx context.Context, f LogFilter, user int) (*gorm.DB, func(), error) {
	return archiveReadDB(context.WithValue(ctx, archiveLogScopeKey{}, archiveLogScope{filter: f}), LOG_DB, f.StartTimestamp, f.EndTimestamp, user)
}

// TEMP objects belong to this request's single read-only archive connection.
// Reuse the regular filters, role checks, sorting, aggregation and pagination.
func openArchiveView(ctx context.Context, pg *gorm.DB, path string, routes []monthArchiveRoute, start, end int64, user int) (*gorm.DB, func(), error) {
	noop := func() {}
	if len(routes) == 0 || !completeArchiveRounds(routes) {
		return nil, noop, errArchiveIntegrity
	}
	dataset := archiveDataset(routes[0].Dataset)
	if dataset != "logs" && dataset != "billing" {
		return nil, noop, errArchiveIntegrity
	}
	pinned := make([]string, 0, len(routes))
	var pending []ArchiveReceipt
	for _, r := range routes {
		if r.Changed || r.Format != 2 || archiveDataset(r.Dataset) != dataset {
			return nil, noop, fmt.Errorf("%w: %s %s", errArchiveIntegrity, r.Dataset, time.Unix(r.Month, 0).In(UsageAnalyticsZone()).Format("2006-01"))
		}
		if !archiveReceiptReady(path, r.ArchiveReceipt) {
			pending = append(pending, r.ArchiveReceipt)
		}
		// Validated above as logs, billing, or logs.<decimal>. SQLite view
		// definitions cannot contain bound parameters.
		pinned = append(pinned, fmt.Sprintf("(%d,'%s')", r.Month, r.Dataset))
	}
	if len(pending) > 0 {
		if requestArchiveVerification != nil {
			requestArchiveVerification(path, pending)
		}
		return nil, noop, ErrDailyReportResourcePressure
	}
	cold, closeDB, err := openMonthArchive(path, false)
	if err != nil {
		return nil, noop, err
	}
	success := false
	defer func() {
		if !success {
			closeDB()
		}
	}()
	cold = cold.WithContext(ctx)
	for _, r := range routes {
		var receipt ArchiveReceipt
		if err := cold.Where("dataset=? AND month=?", r.Dataset, r.Month).Take(&receipt).Error; err != nil || receipt != r.ArchiveReceipt || !archiveReceiptReady(path, r.ArchiveReceipt) {
			return nil, noop, errArchiveIntegrity
		}
	}
	scopeSQL := "(month,dataset) IN (VALUES " + strings.Join(pinned, ",") + ")"
	table, kind := "logs", "log"
	var model any = &Log{}
	if dataset == "billing" {
		table, kind, model = "billing_report_lines", "line", &billingReportLine{}
	}
	stmt := &gorm.Statement{DB: cold}
	if err := stmt.Parse(model); err != nil {
		return nil, noop, err
	}
	var columns []string
	for _, f := range stmt.Schema.Fields {
		if f.DBName == "" {
			continue
		}
		key := f.Name
		if dataset == "logs" {
			key = strings.Split(f.StructField.Tag.Get("json"), ",")[0]
		}
		expr := "json_extract(CAST(payload AS TEXT),'$." + key + "')"
		if f.DBName == "month_start" {
			expr = "month"
		} else if f.FieldType.Kind() == reflect.String {
			expr = "coalesce(" + expr + ",'')"
		}
		columns = append(columns, expr+" AS "+stmt.Quote(f.DBName))
	}
	constraints := " AND created_at>=" + strconv.FormatInt(start, 10)
	if end > 0 {
		constraints += " AND created_at<=" + strconv.FormatInt(end, 10)
	}
	if user > 0 {
		constraints += " AND user_id=" + strconv.Itoa(user)
	}
	if scope, ok := ctx.Value(archiveLogScopeKey{}).(archiveLogScope); ok && dataset == "logs" {
		if len(scope.sessionKeys) > 0 {
			// Historic archives indexed only task events. Restrict the projection
			// by the exact frozen session IDs, including the live tail.
			if err := cold.Exec("CREATE TEMP TABLE session_keys(request_id TEXT PRIMARY KEY)").Error; err != nil {
				return nil, noop, err
			}
			keys, err := common.Marshal(scope.sessionKeys)
			if err != nil {
				return nil, noop, err
			}
			if err := cold.Exec("INSERT OR IGNORE INTO session_keys SELECT value FROM json_each(?)", string(keys)).Error; err != nil {
				return nil, noop, err
			}
			constraints += " AND json_extract(CAST(payload AS TEXT),'$.request_id') IN (SELECT request_id FROM session_keys)"
		}
		if len(scope.taskEvents) > 0 {
			// Task event reads must restrict both halves of the view.
			// Bind keys in the private session, never interpolate event text.
			if !cold.Migrator().HasColumn(&archiveEntry{}, "TaskEvent") {
				return nil, noop, errArchiveIntegrity
			}
			if err := cold.Exec("CREATE TEMP TABLE delivery_keys(request_id TEXT PRIMARY KEY)").Error; err != nil {
				return nil, noop, err
			}
			keys, err := common.Marshal(scope.taskEvents)
			if err != nil {
				return nil, noop, err
			}
			if err := cold.Exec("INSERT OR IGNORE INTO delivery_keys SELECT value FROM json_each(?)", string(keys)).Error; err != nil {
				return nil, noop, err
			}
			constraints += " AND task_event IN (SELECT request_id FROM delivery_keys)"
		}
		if p := scope.export; p != nil {
			constraints += " AND source_id>" + strconv.FormatInt(p.CursorId, 10)
			if p.UpperId > 0 {
				constraints += " AND source_id<=" + strconv.FormatInt(p.UpperId, 10)
			}
		}
		if scope.filter.TokenID != 0 {
			constraints += " AND token_id=" + strconv.Itoa(scope.filter.TokenID)
		}
		if len(scope.sourceIDs) > 0 {
			var keys []string
			for _, v := range scope.sourceIDs {
				keys = append(keys, strconv.FormatInt(v, 10))
			}
			constraints += " AND source_id IN (" + strings.Join(keys, ",") + ")"
		}
	}
	for _, q := range []string{
		"PRAGMA case_sensitive_like=ON",
		"CREATE TEMP TABLE live(month INTEGER,payload BLOB)",
		"CREATE TEMP VIEW " + table + " AS SELECT " + strings.Join(columns, ",") + " FROM (SELECT month,payload FROM archive_entries WHERE kind='" + kind + "' AND " + scopeSQL + constraints + " UNION ALL SELECT month,payload FROM live)",
	} {
		if err := cold.Exec(q).Error; err != nil {
			return nil, noop, err
		}
	}
	// Stream just the authorized online range. An identity present in both
	// stores is counted once only when the original content matches exactly.
	q := pg.Model(model).Where("created_at>=?", start)
	if end > 0 {
		q = q.Where("created_at<=?", end)
	}
	if user > 0 {
		q = q.Where("user_id=?", user)
	}
	if dataset == "billing" {
		// The online half of a mixed read is partitioned by Shanghai month,
		// not by created_at. Both timestamp bounds are inclusive here.
		if start > 0 && end >= start {
			q = q.Where("(month_start BETWEEN ? AND ? OR month_start IS NULL OR month_start = 0)",
				naturalMonthStartAt(start), naturalMonthStartAt(end))
		}
	}
	if scope, ok := ctx.Value(archiveLogScopeKey{}).(archiveLogScope); ok && dataset == "logs" {
		if scope.preserveLogNulls {
			q = q.Select(consumptionLogColumns)
		}
		if scope.export != nil {
			q, err = scope.export.apply(q)
			if scope.upper {
				q = q.Order("id DESC").Limit(1)
			} else {
				q = q.Order("id ASC").Limit(scope.export.Limit)
			}
		} else {
			q, err = scope.filter.apply(q)
		}
		if err != nil {
			return nil, noop, err
		}
		if len(scope.sessionKeys) > 0 {
			q = q.Where("request_id IN ?", scope.sessionKeys)
		}
		if len(scope.taskEvents) > 0 {
			q = q.Where("request_id IN ?", scope.taskEvents)
		}
		if len(scope.sourceIDs) > 0 {
			q = q.Where("id IN ?", scope.sourceIDs)
		}
		if scope.limit > 0 {
			if user > 0 || scope.byID {
				if scope.after.Time > 0 {
					q = q.Where("id<?", scope.after.ID)
				}
				q = q.Order("id DESC")
			} else {
				if scope.after.Time > 0 {
					q = q.Where("(created_at,id)<(?,?)", scope.after.Time, scope.after.ID)
				}
				q = q.Order("created_at DESC,id DESC")
			}
			q = q.Limit(scope.limit)
		}
	}
	rows, err := q.Rows()
	if err != nil {
		return nil, noop, err
	}
	defer rows.Close()
	hasTaskKeys := dataset == "logs" && cold.Migrator().HasColumn(&archiveEntry{}, "TaskEvent")
	err = cold.Transaction(func(tx *gorm.DB) error {
		for rows.Next() {
			var row any
			var id, at int64
			var generation string
			var taskKey *string
			var logRow consumptionLogRow
			if dataset == "logs" {
				if err := pg.ScanRows(rows, &logRow); err != nil {
					return err
				}
				l := logRow.Log
				row, id, at = l, int64(l.Id), l.CreatedAt
				taskKey = archiveTaskKey(l.RequestId)
			} else {
				var l billingReportLine
				if err := pg.ScanRows(rows, &l); err != nil {
					return err
				}
				row, id, at, generation = l, l.SourceID, l.CreatedAt, l.Generation
			}
			raw, err := common.Marshal(row)
			if err != nil {
				return err
			}
			var matches []archiveEntry
			lookup := tx.Where(scopeSQL).Where("source_id=? AND kind=?", id, kind)
			if dataset == "billing" {
				lookup = lookup.Where("json_extract(CAST(payload AS TEXT),'$.Generation')=?", generation)
			}
			if err := lookup.Limit(2).Find(&matches).Error; err != nil {
				return err
			}
			if len(matches) > 0 {
				if len(matches) != 1 || !bytes.Equal(raw, matches[0].Payload) {
					return errArchiveIntegrity
				}
				continue
			}
			if taskKey != nil && hasTaskKeys {
				var conflict []archiveEntry
				if err := tx.Select("sequence").Where(scopeSQL).Where("task_event=?", *taskKey).Limit(1).Find(&conflict).Error; err != nil {
					return err
				}
				if len(conflict) != 0 {
					return errArchiveIntegrity
				}
			}
			if logRow.QuotaMissing || logRow.PromptMissing || logRow.CompletionMissing {
				// Keep the archive overlap comparison above in its original
				// format. Only the private live projection needs these nulls.
				var fields map[string]json.RawMessage
				if err := common.Unmarshal(raw, &fields); err != nil {
					return err
				}
				for name, missing := range map[string]bool{"quota": logRow.QuotaMissing, "prompt_tokens": logRow.PromptMissing, "completion_tokens": logRow.CompletionMissing} {
					if missing {
						fields[name] = nil
					}
				}
				raw, err = common.Marshal(fields)
				if err != nil {
					return err
				}
			}
			if err := tx.Exec("INSERT INTO live(month,payload) VALUES(?,?)", naturalMonthStartAt(at), raw).Error; err != nil {
				return err
			}
		}
		return rows.Err()
	})
	if err != nil {
		return nil, noop, err
	}
	success = true
	return cold, closeDB, nil
}

func verifyArchiveRead(ctx context.Context, pg *gorm.DB, path string, r monthArchiveRoute) error {
	end, err := archiveWindow(r.Month, r.Dataset)
	if err != nil {
		return err
	}
	var rounds []monthArchiveRoute
	if err := archiveRouteScope(pg, archiveDataset(r.Dataset)).Where("month=? AND state IN ?", r.Month, []string{"detached", "released"}).Find(&rounds).Error; err != nil {
		return err
	}
	var expected int64
	for _, round := range rounds {
		if err := checkArchiveFile(ctx, path, round.ArchiveReceipt); err != nil {
			return err
		}
		expected += round.Events
	}
	db, closeDB, err := openArchiveView(ctx, pg, path, rounds, r.Month, end-1, 0)
	if err != nil {
		return err
	}
	defer closeDB()
	var total int64
	parent, _, _ := archivePartition(r.Dataset, r.Month)
	if err := db.Table(parent).Count(&total).Error; err != nil {
		return err
	}
	if total < expected {
		return errArchiveIntegrity
	}
	return nil
}
