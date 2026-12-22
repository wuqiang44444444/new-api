package model

import (
	"context"
)

// Only outstanding items have a locator. A day with millions of completed
// rows needs no pending-state index on the detail partition.
type consumptionOpen struct {
	Day        int64 `gorm:"primaryKey;autoIncrement:false;index:idx_consumption_open_customer"`
	Source     int   `gorm:"primaryKey;autoIncrement:false"`
	IdentityID int64 `gorm:"primaryKey;autoIncrement:false"`
	SourceID   int64
	// Only pending settlements without a detail need a separate owner.
	UserID int `gorm:"index:idx_consumption_open_customer"`
	AppID  int
}

// Read the stored receipt and the original report identity only. No log,
// channel credentials or provider call is needed to finish this item.
func (w consumptionWorker) receipts(ctx context.Context, day int64, items []consumptionOpen) error {
	var rows []consumptionFact
	err := w.batch(ctx, 0, func(ctx context.Context) error {
		ids := make([]int64, len(items))
		for i, item := range items {
			ids[i] = item.IdentityID
		}
		var matches []struct {
			UpstreamUsageReceipt
			UserID, AppID int
			FinishedAt    int64
		}
		err := usageReportMainDB(ctx).WithContext(ctx).Table("consumption_details d").
			Select("r.*,d.user_id,d.app_id,d.finished_at").
			Joins("JOIN upstream_usage_receipts r ON r.log_id=d.source_id AND r.channel_id=d.channel_id").
			Where("d.day=? AND d.identity_id IN ?", day, ids).Scan(&matches).Error
		if err != nil {
			return err
		}
		for _, r := range matches {
			rows = append(rows, consumptionFact{Key: []any{"sync", r.UserID, r.AppID, r.RequestID}, Receipt: true,
				Line: consumptionDetail{SourceID: r.LogID, FinishedAt: r.FinishedAt, Group: consumptionGroup{UserID: r.UserID, AppID: r.AppID, ChannelID: r.ChannelID}, Upstream: consumptionReceiptMeters(r.UpstreamUsageReceipt)}})
		}
		return nil
	})
	if err != nil || len(rows) == 0 {
		return err
	}
	return w.completePage(ctx, day, consumptionLogs, rows, nil)
}
