//go:build reportbench

package common

import (
	"sync/atomic"
	"time"
)

// Only the isolated relay benchmark collects individual durations.
var ReportBenchSample atomic.Pointer[func(ReportForegroundOperation, time.Duration)]

func observeReportDuration(op ReportForegroundOperation, d time.Duration) {
	if fn := ReportBenchSample.Load(); fn != nil {
		(*fn)(op, d)
	}
}
