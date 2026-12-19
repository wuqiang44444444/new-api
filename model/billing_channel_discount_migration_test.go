package model

import (
	"time"
)

func channelDiscountPeriod(month time.Month, year int) int64 {
	location := time.FixedZone("Asia/Shanghai", 8*60*60)
	return time.Date(year, month, 1, 0, 0, 0, 0, location).Unix()
}
