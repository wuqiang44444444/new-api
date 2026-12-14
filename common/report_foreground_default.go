//go:build !reportbench

package common

import "time"

func observeReportDuration(ReportForegroundOperation, time.Duration) {}
