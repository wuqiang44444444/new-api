package model

import (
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
