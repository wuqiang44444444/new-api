package model

import (
	"context"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
)

const dailyReportCloseDelay = 3 * 3600

func DailyReportSourceSupported() bool {
	return !common.UsingLogDatabase(common.DatabaseTypeClickHouse)
}

type usageReportSourceKey struct{}

type usageReportSource struct {
	main *gorm.DB
	logs *gorm.DB
}

// OpenUsageReportSource keeps report reads and pressure probes off the
// foreground pools, even when the gateway and report share a database.
func OpenUsageReportSource(ctx context.Context) (context.Context, func(), error) {
	main, _, err := chooseDB("SQL_DSN", false)
	if err != nil {
		return ctx, nil, err
	}
	mainSQL, err := main.DB()
	if err != nil {
		return ctx, nil, err
	}
	mainSQL.SetMaxOpenConns(1)
	mainSQL.SetMaxIdleConns(1)
	source := usageReportSource{main: main, logs: main}
	logPool := mainSQL
	closeSource := func() { _ = mainSQL.Close() }
	if LOG_DB != DB {
		logs, _, err := chooseDB("LOG_SQL_DSN", true)
		if err != nil {
			closeSource()
			return ctx, nil, err
		}
		logSQL, err := logs.DB()
		if err != nil {
			closeSource()
			return ctx, nil, err
		}
		logSQL.SetMaxOpenConns(1)
		logSQL.SetMaxIdleConns(1)
		logPool = logSQL
		source.logs = logs
		closeSource = func() {
			_ = logSQL.Close()
			_ = mainSQL.Close()
		}
	}
	if source.logs.Dialector.Name() == "postgres" || (BillingStatementsPaused() && source.main == source.logs) {
		// Admission needs a fresh connection while the coverage reader holds
		// the log snapshot on the first connection.
		logPool.SetMaxOpenConns(2)
	}
	return context.WithValue(ctx, usageReportSourceKey{}, source), closeSource, nil
}

func usageReportMainDB(ctx context.Context) *gorm.DB {
	if source, ok := ctx.Value(usageReportSourceKey{}).(usageReportSource); ok {
		return source.main
	}
	return DB
}

func usageReportLogDB(ctx context.Context) *gorm.DB {
	if source, ok := ctx.Value(usageReportSourceKey{}).(usageReportSource); ok {
		return source.logs
	}
	return LOG_DB
}
