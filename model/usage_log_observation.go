package model

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
)

// Request-local stages only. Pool deltas also include unrelated concurrent work.
type usageLogReadObservation struct {
	operation, phase string
	started, since   time.Time
	waits            int64
	waitSeconds      float64
	stages           map[string]int64
}

func observeUsageLogRead(operation string) usageLogReadObservation {
	waits, seconds := CustomerExportLogDatabasePressure()
	now := time.Now()
	return usageLogReadObservation{
		operation: operation, phase: "source", started: now, since: now,
		waits: waits, waitSeconds: seconds, stages: make(map[string]int64),
	}
}

func (o *usageLogReadObservation) stage(next string) {
	now := time.Now()
	o.stages[o.phase] += now.Sub(o.since).Microseconds()
	o.since, o.phase = now, next
}

func (o *usageLogReadObservation) finish(ctx context.Context, err error) {
	elapsed := time.Since(o.started)
	warn := err != nil || elapsed >= defaultSlowThresholdMs*time.Millisecond
	if !warn && !common.DebugEnabled {
		return
	}
	o.stage("")
	waits, seconds := CustomerExportLogDatabasePressure()
	outcome := "ok"
	if err != nil {
		outcome = "error"
		if ctx.Err() == context.DeadlineExceeded {
			outcome = "timeout"
		} else if ctx.Err() == context.Canceled {
			outcome = "canceled"
		}
	}
	const message = "usage_log_read operation=%s outcome=%s elapsed_us=%d stages_us=%v pool_wait_count_delta=%d pool_wait_ms_delta=%.2f"
	if warn {
		logger.LogWarn(ctx, message, o.operation, outcome, elapsed.Microseconds(), o.stages, waits-o.waits, 1000*(seconds-o.waitSeconds))
	} else {
		logger.LogDebug(ctx, message, o.operation, outcome, elapsed.Microseconds(), o.stages, waits-o.waits, 1000*(seconds-o.waitSeconds))
	}
}
