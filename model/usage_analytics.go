package model

import (
	"errors"
	"strings"
	"time"
)

// 统一解析报表的北京时间自然日、周和月范围。
const (
	UsageAnalyticsPeriodDay   = "day"
	UsageAnalyticsPeriodWeek  = "week"
	UsageAnalyticsPeriodMonth = "month"

	// UsageAnalyticsTimezone 是统计归属时区；自然周为周一至周日。
	UsageAnalyticsTimezone = "Asia/Shanghai"

	// Retained only to identify retired jobs during handoff.
	CustomerExportJobTypeUsageSummary = "usage_summary"
)

// usageAnalyticsLocation 是固定偏移时区：无夏令时，日界与周界按 86400 秒稳定计算。
var usageAnalyticsLocation = time.FixedZone(UsageAnalyticsTimezone, 8*60*60)

// UsageAnalyticsDay 是范围中的一个日历日；End 为排他边界。
// Future 表示该日尚未开始，只能显示“未到日期”，不能当作真实零用量。
type UsageAnalyticsDay struct {
	Date   string `json:"date"`
	Start  int64  `json:"start"`
	End    int64  `json:"end"`
	Future bool   `json:"future,omitempty"`
}

// UsageAnalyticsPeriod 是服务端推导的查询范围；客户端只提供 day|week|month 与一个
// 上海时区日历日期，不能提交任意起止时间。
type UsageAnalyticsPeriod struct {
	Period         string              `json:"period"`
	Date           string              `json:"date"`
	StartTimestamp int64               `json:"start_timestamp"`
	EndTimestamp   int64               `json:"end_timestamp"` // 排他
	Timezone       string              `json:"timezone"`
	Days           []UsageAnalyticsDay `json:"days"`
}

// ResolveUsageAnalyticsPeriod 按北京时间解析自然日、周一开始的自然周或自然月。
func ResolveUsageAnalyticsPeriod(period string, date string, now int64) (UsageAnalyticsPeriod, error) {
	dayStart, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(date), usageAnalyticsLocation)
	if err != nil {
		return UsageAnalyticsPeriod{}, errors.New("date must be YYYY-MM-DD in Asia/Shanghai")
	}
	var start, end time.Time
	switch period {
	case UsageAnalyticsPeriodDay:
		start, end = dayStart, dayStart.AddDate(0, 0, 1)
	case UsageAnalyticsPeriodWeek:
		offset := (int(dayStart.Weekday()) + 6) % 7 // 周一为 0
		monday := dayStart.AddDate(0, 0, -offset)
		start, end = monday, monday.AddDate(0, 0, 7)
	case UsageAnalyticsPeriodMonth:
		start = dayStart.AddDate(0, 0, 1-dayStart.Day())
		end = start.AddDate(0, 1, 0)
	default:
		return UsageAnalyticsPeriod{}, errors.New("period must be day, week or month")
	}
	result := UsageAnalyticsPeriod{
		Period:         period,
		Date:           strings.TrimSpace(date),
		StartTimestamp: start.Unix(),
		EndTimestamp:   end.Unix(),
		Timezone:       UsageAnalyticsTimezone,
		Days:           make([]UsageAnalyticsDay, 0, end.Sub(start)/(24*time.Hour)),
	}
	for cursor := start; cursor.Before(end); cursor = cursor.AddDate(0, 0, 1) {
		dayEnd := cursor.AddDate(0, 0, 1)
		result.Days = append(result.Days, UsageAnalyticsDay{
			Date:   cursor.Format("2006-01-02"),
			Start:  cursor.Unix(),
			End:    dayEnd.Unix(),
			Future: cursor.Unix() > now,
		})
	}
	return result, nil
}

// 使用结果分类：稳定的生命周期分类，不从错误文案推断。
const (
	usageResultSuccess   = "success"
	usageResultFailure   = "failure"
	usageResultCancelled = "cancelled"
	usageResultOther     = "other"
)

// UsageAnalyticsZone exposes the fixed statistics timezone for readers that
// rebuild calendar boundaries from persisted timestamps.
func UsageAnalyticsZone() *time.Location {
	return usageAnalyticsLocation
}
