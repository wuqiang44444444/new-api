package model

import (
	"errors"
	"sort"
	"time"

	"gorm.io/gorm"
)

// Routing is a property of the business day, independent of the clock of
// the worker. Storage metadata is excluded from evidence and archive JSON.
func (g *billingReportGeneration) BeforeCreate(_ *gorm.DB) error {
	g.MonthStart = naturalMonthStartAt(g.Start)
	return nil
}

// Ordinary tables upgraded in place may have old NULL or zero keys.
// Managed parents reject both. Leave ordinary SQLite/MySQL plans alone.
func billingLinesForDay(db *gorm.DB, start int64) *gorm.DB {
	if db.Dialector.Name() != "postgres" {
		return db
	}
	return db.Where("(month_start = ? OR month_start IS NULL OR month_start = 0)", naturalMonthStartAt(start))
}

// An export may outlive the current head. Resolve the month from its frozen
// generation, never from the current day pointer or the time of export.
func billingLinesForGeneration(db *gorm.DB, id string) *gorm.DB {
	if db.Dialector.Name() != "postgres" {
		return db
	}
	return db.Where("(month_start = (SELECT month_start FROM billing_report_generations WHERE id = ?) OR month_start IS NULL OR month_start = 0)", id)
}

func billingLineMonths(starts []int64) []int64 {
	seen := map[int64]bool{0: true}
	for _, start := range starts {
		seen[naturalMonthStartAt(start)] = true
	}
	months := make([]int64, 0, len(seen))
	for month := range seen {
		months = append(months, month)
	}
	sort.Slice(months, func(i, j int) bool { return months[i] < months[j] })
	return months
}

// A populated ordinary table only needs a nullable routing column at
// upgrade. Do not queue an ALTER behind application readers. The separate
// maintenance command owns the backfill, constraints and layout switch.
func prepareBillingRoutingColumns(db *gorm.DB) error {
	if db.Dialector.Name() != "postgres" {
		return nil
	}
	var missing []string
	if err := db.Raw(`SELECT c.relname FROM pg_class c
 WHERE c.oid IN (to_regclass('billing_report_generations'),to_regclass('billing_report_lines'))
 AND c.relkind='r' AND NOT EXISTS (SELECT FROM pg_attribute WHERE attrelid=c.oid AND attname='month_start' AND NOT attisdropped)`).Scan(&missing).Error; err != nil {
		return err
	}
	if len(missing) == 0 {
		return nil
	}
	for attempt := 0; ; attempt++ {
		err := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("SET LOCAL lock_timeout='20ms'").Error; err != nil {
				return err
			}
			for _, table := range missing {
				if table != "billing_report_generations" && table != "billing_report_lines" {
					return ErrBillingMonthGate
				}
				if err := tx.Exec("LOCK TABLE ONLY " + table + " IN ACCESS EXCLUSIVE MODE NOWAIT").Error; err != nil {
					return err
				}
				if err := tx.Exec("ALTER TABLE " + table + " ADD COLUMN IF NOT EXISTS month_start bigint").Error; err != nil {
					return err
				}
			}
			return nil
		})
		var state interface{ SQLState() string }
		if attempt >= 4 || !errors.As(err, &state) || state.SQLState() != "55P03" {
			return err
		}
		// Retry outside the transaction. Never queue an exclusive lock behind readers.
		timer := time.NewTimer(25 * time.Millisecond << attempt)
		select {
		case <-timer.C:
		case <-db.Statement.Context.Done():
			timer.Stop()
			return db.Statement.Context.Err()
		}
	}
}
