package model

import (
	"fmt"
)

// A historical hole is not evidence of a zero bill. Existing heads use
// the stronger frozen-coverage checks in migration and recheck instead.
var errMissingReportSource = fmt.Errorf("missing historical report source: %w", ErrDailyReportDeferred)
