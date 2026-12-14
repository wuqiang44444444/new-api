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
		if stage.restoration != nil {
			var retries int64
			if err := db.Model(&dailyReportRetry{}).Where("start=? AND kind=?", stage.Start, stage.Kind).Count(&retries).Error; err != nil || retries != 0 {
				return false
			}
			if stage.Kind == DailyReportUsage {
				head = head.Where("incomplete=? AND COALESCE(historical_source,'')=''", stage.Incomplete)
			} else {
				head = head.Where("EXISTS (SELECT 1 FROM billing_report_generations g WHERE g.id=? AND g.incomplete=? AND COALESCE(g.historical_source,'')='')", expected, stage.Incomplete)
			}
		}
		if stage.reused {
			head = head.Where("checked_at=?", stage.AsOf)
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
