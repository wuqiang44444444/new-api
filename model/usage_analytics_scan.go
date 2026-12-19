package model

import (
	"time"
)

func usageMonthStart(timestamp int64) int64 {
	local := time.Unix(timestamp, 0).In(usageAnalyticsLocation)
	return time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, usageAnalyticsLocation).Unix()
}
