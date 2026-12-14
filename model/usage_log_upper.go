package model

import (
	"time"

	"gorm.io/gorm"
)

// Probe the months containing the default hour in the page's repeatable-read
// transaction. A maximum over a superset is exact only if it belongs to the
// requested window. Backfills and future timestamps can invalidate the probe.
func usageLogPageUpperID(db *gorm.DB, start, end int64, latest bool, observation *usageLogReadObservation) (int64, error) {
	if latest && db.Dialector.Name() == "postgres" {
		observation.stage("upper_probe")
		nextMonth := time.Unix(naturalMonthStartAt(end), 0).In(UsageAnalyticsZone()).AddDate(0, 1, 0).Unix()
		var top struct{ ID, CreatedAt int64 }
		probe := db.Model(&Log{}).Select("id, created_at").
			Where("created_at >= ? AND created_at < ?", naturalMonthStartAt(start), nextMonth).
			Order("id DESC").Limit(1).Find(&top)
		if probe.Error != nil {
			return 0, probe.Error
		}
		if probe.RowsAffected == 1 && top.CreatedAt >= start && top.CreatedAt <= end {
			return top.ID, nil
		}
	}
	observation.stage("upper_range")
	return logWindowUpperID(db, start, end)
}
