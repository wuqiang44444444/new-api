package model

import "gorm.io/gorm"

func confirmDailyReportPublication(db *gorm.DB, stages []dailyReportStage, preserved map[DailyReportScope]bool, acknowledged map[int64]int64) bool {
	for _, stage := range stages {
		var pending int64
		if err := db.Model(&dailyReportStage{}).Where("generation = ?", stage.Generation).Count(&pending).Error; err != nil || pending != 0 {
			return false
		}
		expected := stage.Generation
		if preserved[DailyReportScope{Start: stage.Start, Kind: stage.Kind}] {
			expected = stage.Previous
		}
		head := db.Model(&billingReportHead{})
		if stage.Kind == DailyReportUsage {
			head = db.Model(&usageReportDay{})
		}
		var matches int64
		if err := head.Where("start = ? AND generation = ?", stage.Start, expected).Count(&matches).Error; err != nil || matches != 1 {
			return false
		}
	}
	for day, revision := range acknowledged {
		var pending int64
		if err := db.Model(&billingReportRebuild{}).Where("start = ? AND requested_at = ?", day, revision).Count(&pending).Error; err != nil || pending != 0 {
			return false
		}
	}
	return true
}
