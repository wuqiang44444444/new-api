package model

import (
	"context"
	"database/sql"

	"github.com/glebarez/sqlite"
	"gorm.io/driver/clickhouse"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// On-demand summaries must not occupy the log writer's pool. Each admitted
// request opens one private reader and closes it before returning its slot.
var usageLogSummarySlot = make(chan struct{}, 1)

func openUsageLogSummarySource(ctx context.Context, filter LogFilter, userID int) (*gorm.DB, func(), error) {
	pool, err := openUsageLogSummaryPool(LOG_DB)
	if err != nil {
		return nil, nil, err
	}
	pool.SetMaxOpenConns(1)
	// WithContext clones the config and statement. Keep log query callbacks
	// and error protection, but never borrow the foreground connection pool.
	db := LOG_DB.WithContext(ctx)
	db.ConnPool, db.Statement.ConnPool = pool, pool
	ctx = context.WithValue(ctx, archiveLogScopeKey{}, archiveLogScope{filter: filter})
	source, release, err := archiveReadDB(ctx, db, filter.StartTimestamp, filter.EndTimestamp, userID)
	if err != nil {
		pool.Close()
		return nil, nil, err
	}
	closeSource := func() {
		release()
		pool.Close()
	}
	if source.Dialector.Name() != "postgres" {
		return source, closeSource, nil
	}

	// A single parallel scan can saturate the CPUs needed for online writes.
	// Keep the setting local to this read, including behind a transaction pooler.
	if _, inTx := source.Statement.ConnPool.(gorm.TxCommitter); !inTx {
		source = source.Begin(&sql.TxOptions{ReadOnly: true})
		if source.Error != nil {
			closeSource()
			return nil, nil, source.Error
		}
		release = func() { source.Rollback() }
	}
	if err := source.Exec("SET LOCAL max_parallel_workers_per_gather = 0").Error; err != nil {
		closeSource()
		return nil, nil, err
	}
	return source, closeSource, nil
}

func openUsageLogSummaryPool(db *gorm.DB) (*sql.DB, error) {
	// Use the active log database, including split log deployments. Avoid
	// re-running the drivers' version probes outside the request context.
	switch d := db.Dialector.(type) {
	case postgresMigrationDialector:
		if d.Conn != nil {
			return nil, gorm.ErrInvalidDB
		}
	case *postgres.Dialector:
		if d.Conn != nil {
			return nil, gorm.ErrInvalidDB
		}
	case mysqlMigrationDialector:
		return sql.Open(d.DriverName, d.DSN)
	case *mysql.Dialector:
		return sql.Open(d.DriverName, d.DSN)
	case clickHouseDialector:
		return sql.Open(d.DriverName, d.DSN)
	case *clickhouse.Dialector:
		return sql.Open(d.DriverName, d.DSN)
	case sqliteDialector:
		return sql.Open(sqlite.DriverName, d.DSN)
	case *sqlite.Dialector:
		return sql.Open(sqlite.DriverName, d.DSN)
	default:
		return nil, gorm.ErrInvalidDB
	}
	// PostgreSQL must retain the gateway's pgx simple-protocol settings.
	reader, err := gorm.Open(db.Dialector, &gorm.Config{DisableAutomaticPing: true, Logger: logger.Discard})
	if err != nil {
		return nil, err
	}
	return reader.DB()
}
