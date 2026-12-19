package model

import (
	"context"
	"time"

	"gorm.io/gorm"
)

// Storage readiness is independent of the old report layout and of the
// publication of the first day. A missing active log store on restart is
// not evidence of a new installation.
func prepareConsumptionStorage(ctx context.Context, main, logs *gorm.DB, now time.Time) error {
	if main == nil || logs == nil {
		return errMissingReportSource
	}
	if err := checkConsumptionEvidenceTables(main.WithContext(ctx)); err != nil {
		return err
	}
	fresh, err := newConsumptionDatabase(ctx, main)
	if err != nil {
		return err
	}
	if err := prepareConsumptionLogs(ctx, logs, now, fresh); err != nil {
		return err
	}
	first := consumptionDate(now.Unix()) - billingReportDaySeconds
	last := time.Unix(naturalMonthStartAt(now.Unix()), 0).In(UsageAnalyticsZone()).AddDate(0, 1, 0).Unix()
	main = main.WithContext(ctx)
	if err := prepareConsumptionSchema(main, first, last, true); err != nil {
		return err
	}
	if ok, err := consumptionPartitioned(main); err != nil || !ok {
		return err
	}
	// Once a date has a checkpoint, even a completely detached historical
	// month must block service. Read day heads and the catalog only.
	var bounds []string
	if err := main.Raw("SELECT pg_get_expr(c.relpartbound,c.oid) FROM pg_inherits i JOIN pg_class c ON c.oid=i.inhrelid WHERE i.inhparent='consumption_details'::regclass").Scan(&bounds).Error; err != nil {
		return err
	}
	attached := map[string]bool{}
	for _, b := range bounds {
		attached[b] = true
	}
	var days []int64
	if err := main.Model(&consumptionDay{}).Pluck("day", &days).Error; err != nil {
		return err
	}
	for _, day := range days {
		start := time.Unix(naturalMonthStartAt(day), 0).In(UsageAnalyticsZone())
		if !attached[consumptionMonthBound(start.Unix(), start.AddDate(0, 1, 0).Unix())] {
			return errConsumptionPartition
		}
	}
	return nil
}

func newConsumptionDatabase(ctx context.Context, main *gorm.DB) (bool, error) {
	fresh := !main.Migrator().HasTable(&consumptionDay{})
	if fresh && main.Migrator().HasTable(&Setup{}) {
		var setup Setup
		q := main.WithContext(ctx).Limit(1).Find(&setup)
		if q.Error != nil {
			return false, q.Error
		}
		fresh = q.RowsAffected == 0
	}
	return fresh, nil
}

// Standalone InitLogDB callers also need a writable log store on first
// install. The gateway defers all layout work until the ownership check.
func initializeLogStore() error {
	if BillingStatementsPaused() || LOG_DB.Migrator().HasTable(&Log{}) {
		return nil
	}
	if DB == nil {
		return errMissingReportSource
	}
	ctx := context.Background()
	fresh, err := newConsumptionDatabase(ctx, DB)
	if err != nil {
		return err
	}
	if !fresh {
		return errLogPartitionUnsafe
	}
	return prepareConsumptionLogs(ctx, LOG_DB, time.Now(), true)
}

func InitConsumption(ctx context.Context) error {
	if !DailyReportSourceSupported() {
		return nil
	}
	if err := PrepareConsumption(ctx, DB, LOG_DB, time.Now()); err != nil {
		return err
	}
	statementPause.Store(false)
	return nil
}

func PrebuildConsumptionMonths(ctx context.Context, now time.Time, admit func() bool) error {
	db := usageReportMainDB(ctx)
	if db.Dialector.Name() != "postgres" {
		return nil
	}
	return executeDailyReportBatch(ctx, func(ctx context.Context) error {
		month := time.Unix(naturalMonthStartAt(now.Unix()), 0).In(UsageAnalyticsZone())
		for range 2 {
			if err := ensureConsumptionMonth(db.WithContext(ctx), month.Unix(), admit); err != nil {
				return err
			}
			month = month.AddDate(0, 1, 0)
		}
		return nil
	})
}

// The worker has already obtained write admission. Maintenance supplies a
// separate DDL gate, required only for a missing leaf.
func ensureConsumptionMonth(db *gorm.DB, day int64, admit func() bool) error {
	if ok, err := consumptionPartitioned(db); err != nil || !ok {
		return err
	}
	month := time.Unix(naturalMonthStartAt(day), 0).In(UsageAnalyticsZone())
	leaf := "consumption_details_" + month.Format("200601")
	var bound string
	if err := db.Raw(`SELECT pg_get_expr(c.relpartbound,c.oid) FROM pg_inherits i JOIN pg_class c ON c.oid=i.inhrelid
 WHERE i.inhparent='consumption_details'::regclass AND c.oid=to_regclass(?)`, leaf).Scan(&bound).Error; err != nil {
		return err
	}
	if bound == "" {
		if admit == nil || !admit() {
			return ErrDailyReportResourcePressure
		}
		return prepareConsumptionLayout(db, day, day, true, false)
	}
	if bound != consumptionMonthBound(month.Unix(), month.AddDate(0, 1, 0).Unix()) {
		return errConsumptionPartition
	}
	return nil
}

// Run before automatic migration can recreate an empty dictionary or
// evidence table in a partially restored V2 database.
func checkConsumptionEvidenceTables(db *gorm.DB) error {
	m := db.Migrator()
	if !m.HasTable(&consumptionDetail{}) && !m.HasTable(&consumptionDay{}) && !m.HasTable(&consumptionProgress{}) {
		return nil
	}
	for _, table := range []any{&ProviderURLGroupDisplayName{}, &UpstreamUsageReceipt{}, &UpstreamUsageBinding{}, &BillingStatementRetention{}} {
		if !m.HasTable(table) {
			return errConsumptionPartition
		}
	}
	return nil
}
