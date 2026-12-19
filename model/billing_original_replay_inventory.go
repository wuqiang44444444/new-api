package model

import (
	"context"
	"errors"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm/logger"
)

type CustomerOriginalReplayInventory struct {
	Date        string           `json:"date"`
	Version     int              `json:"replay_version"`
	UpperLogID  int64            `json:"upper_log_id"`
	CoverageGap bool             `json:"source_coverage_gap"`
	Known       int64            `json:"already_known"`
	Replayable  int64            `json:"replayable"`
	Unavailable map[string]int64 `json:"unavailable,omitempty"`

	ImageFullRefundsByMode    map[string]int64 `json:"image_full_refunds_by_mode,omitempty"`
	ImageFullRefundUsageDates map[string]int64 `json:"image_full_refund_usage_dates,omitempty"`
}

// OpenCustomerOriginalReplayInventory opens sources without running gateway
// startup, schema migrations, scheduled jobs, or writes.
func OpenCustomerOriginalReplayInventory(ctx context.Context) (context.Context, func(), error) {
	dsn, logDSN := os.Getenv("SQL_DSN"), os.Getenv("LOG_SQL_DSN")
	if dsn == "" {
		return ctx, nil, errors.New("SQL_DSN must identify the billing database")
	}
	if strings.HasPrefix(dsn, "local") || strings.HasPrefix(logDSN, "local") {
		path := os.Getenv("SQLITE_PATH")
		uri, err := url.Parse(path)
		if err != nil || uri.Scheme != "file" || uri.Query().Get("mode") != "ro" {
			return ctx, nil, errors.New("SQLITE_PATH must be a read-only file URI")
		}
		previousPath := common.SQLitePath
		common.SQLitePath = path
		defer func() { common.SQLitePath = previousPath }()
	}
	main, mainType, err := chooseDB("SQL_DSN", false)
	if err != nil {
		return ctx, nil, errors.New("could not open the main database")
	}
	main.Logger = logger.Default.LogMode(logger.Silent)
	mainSQL, err := main.DB()
	if err != nil {
		return ctx, nil, err
	}
	mainSQL.SetMaxOpenConns(1)
	source := usageReportSource{main: main, logs: main}
	logType := mainType
	closeSource := func() { _ = mainSQL.Close() }
	if logDSN != "" {
		if isClickHouseDSN(logDSN) {
			closeSource()
			return ctx, nil, errors.New("daily billing reports require a relational log source")
		}
		logs, kind, err := chooseDB("LOG_SQL_DSN", true)
		if err != nil {
			closeSource()
			return ctx, nil, errors.New("could not open the log database")
		}
		logs.Logger = logger.Default.LogMode(logger.Silent)
		logSQL, err := logs.DB()
		if err != nil {
			closeSource()
			return ctx, nil, err
		}
		logSQL.SetMaxOpenConns(1)
		source.logs, logType = logs, kind
		closeSource = func() {
			_ = logSQL.Close()
			_ = mainSQL.Close()
		}
	}
	priorMain, priorLogs := DB, LOG_DB
	priorMainType, priorLogType := common.MainDatabaseType(), common.LogDatabaseType()
	DB, LOG_DB = source.main, source.logs
	common.SetDatabaseTypes(mainType, logType)
	initCol()
	return context.WithValue(ctx, usageReportSourceKey{}, source), func() {
		closeSource()
		DB, LOG_DB = priorMain, priorLogs
		common.SetDatabaseTypes(priorMainType, priorLogType)
		initCol()
	}, nil
}

// InspectCustomerOriginalReplay uses the report reader and resolver. The
// result is an inventory, not permission to publish without rechecking facts.
func InspectCustomerOriginalReplay(ctx context.Context, date time.Time, userID int) (CustomerOriginalReplayInventory, error) {
	db := usageReportMainDB(ctx).WithContext(ctx)
	start := date.Unix()
	out := CustomerOriginalReplayInventory{Date: date.Format(time.DateOnly), Version: CustomerOriginalReplayVersion}
	var err error
	out.CoverageGap, err = dailyReportKnownLogCleanup(ctx, db, start)
	if err != nil {
		return out, err
	}
	out.UpperLogID, err = readDailyReportLogUpperBound(ctx)
	if err != nil {
		return out, err
	}
	err = scanReplayLogs(ctx, start, date.AddDate(0, 0, 1).Unix(), out.UpperLogID, userID, func(log Log, parsed parsedBillingReconciliationLog) error {
		if log.UserId <= 0 || parsed.isChannelTest {
			return nil
		}
		if finishTime := parsed.imageRefundTaskFinishTime; finishTime != nil {
			if out.ImageFullRefundsByMode == nil {
				out.ImageFullRefundsByMode = make(map[string]int64)
			}
			out.ImageFullRefundsByMode[parsed.billingMode]++
			if *finishTime > 0 {
				if out.ImageFullRefundUsageDates == nil {
					out.ImageFullRefundUsageDates = make(map[string]int64)
				}
				finishDay := time.Unix(*finishTime, 0).In(UsageAnalyticsZone()).Format(time.DateOnly)
				out.ImageFullRefundUsageDates[finishDay]++
			}
		}
		switch {
		case parsed.replayedOriginalQuota != nil && !parsed.unavailable && !parsed.fundingAdjustmentFailed:
			out.Replayable++
		case parsed.originalReplayReason != "" || parsed.replayedOriginalQuota != nil:
			if out.Unavailable == nil {
				out.Unavailable = make(map[string]int64)
			}
			reason := parsed.originalReplayReason
			if reason == "" {
				reason = BillingOriginalReplayUnverified
			}
			out.Unavailable[reason]++
		default:
			out.Known++
		}
		return nil
	})
	return out, err
}
