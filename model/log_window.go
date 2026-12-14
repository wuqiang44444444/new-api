package model

import "gorm.io/gorm"

// logWindowUpperID uses the caller's snapshot and inclusive epoch seconds.
// IDs can arrive out of time order, even across month boundaries.
func logWindowUpperID(db *gorm.DB, start, end int64) (int64, error) {
	q := db.Model(&Log{})
	if start != 0 {
		q = q.Where("created_at >= ?", start)
	}
	if end != 0 {
		q = q.Where("created_at <= ?", end)
	}
	var id int64
	// A backward primary-key scan for an early or empty hour can walk the
	// rest of a month. For short windows keep the time index eligible by
	// preventing PostgreSQL from flattening the range before the aggregate.
	// Longer windows (notably complete months) can use MAX's index probe.
	if db.Dialector.Name() == "postgres" && start > 0 && end >= start && end-start < billingReportDaySeconds {
		err := db.Raw("SELECT COALESCE(MAX(id), 0) FROM (? OFFSET 0) AS window_ids", q.Select("id")).Scan(&id).Error
		return id, err
	}
	err := q.Select("COALESCE(MAX(id), 0)").Scan(&id).Error
	return id, err
}
