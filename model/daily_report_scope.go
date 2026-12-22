package model

import (
	"errors"
)

var ErrDailyReportDeferred = errors.New("daily report date is not ready")
