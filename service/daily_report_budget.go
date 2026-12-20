package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

type dailyReportResumableWorkKey struct{}

const (
	reportInitialWriteRate = 25
	reportMaxWriteRate     = 800
	reportRecoveryWait     = 10 * time.Second
)

type dailyReportBudget struct {
	admission        func(context.Context) reportAdmissionDecision
	speed            adaptiveReportRate
	nextWriteAt      time.Time
	nextBatchAt      time.Time
	pressure         bool
	calibrating      bool
	recovering       bool
	recoveryWaitUsed bool
	pauseReasons     []string
}

var lastReportBudget struct {
	sync.Mutex
	db          *gorm.DB
	nextWriteAt time.Time
}

func (b *dailyReportBudget) withWorkerContext(ctx context.Context) context.Context {
	ctx = model.WithDailyReportWorkerBudget(ctx, b.gate, b.pace, b.writeRate)
	return model.WithDailyReportBatchExecutor(ctx, b.execute)
}

func (b *dailyReportBudget) finish() {
	lastReportBudget.Lock()
	defer lastReportBudget.Unlock()
	if lastReportBudget.db != model.DB || b.nextWriteAt.After(lastReportBudget.nextWriteAt) {
		lastReportBudget.db = model.DB
		lastReportBudget.nextWriteAt = b.nextWriteAt
	}
}

// Initial reads, supplements and pending work share one write schedule.
func (b *dailyReportBudget) claimWrite(rows, rate int) time.Duration {
	lastReportBudget.Lock()
	defer lastReportBudget.Unlock()
	if lastReportBudget.db != model.DB {
		lastReportBudget.db, lastReportBudget.nextWriteAt = model.DB, time.Time{}
	}
	next := b.nextWriteAt
	if lastReportBudget.nextWriteAt.After(next) {
		next = lastReportBudget.nextWriteAt
	}
	if delay := time.Until(next); delay > 0 {
		return delay
	}
	b.nextWriteAt = time.Now().Add(time.Duration(rows) * time.Second / time.Duration(rate))
	lastReportBudget.nextWriteAt = b.nextWriteAt
	return 0
}

func newDailyReportBudget(ctx context.Context) (*dailyReportBudget, error) {
	sample, err := model.DailyReportDatabaseSampler(ctx)
	if err != nil {
		return nil, err
	}
	budget := &dailyReportBudget{
		admission: func(ctx context.Context) reportAdmissionDecision { return checkReportAdmission(ctx, sample) },
	}
	lastReportBudget.Lock()
	defer lastReportBudget.Unlock()
	if lastReportBudget.db == model.DB {
		budget.nextWriteAt = lastReportBudget.nextWriteAt
	}
	return budget, nil
}

func (b *dailyReportBudget) gate(ctx context.Context) error {
	resumable, _ := ctx.Value(dailyReportResumableWorkKey{}).(bool)
	for {
		err := b.validationGate(ctx)
		if !errors.Is(err, model.ErrDailyReportResourcePressure) || ctx.Err() != nil {
			return err
		}
		if !resumable && !b.calibrating {
			if !b.recovering || b.recoveryWaitUsed {
				return err
			}
			b.recoveryWaitUsed = true
			return b.waitForRecovery(ctx)
		}
		if err := waitDailyReportBudget(ctx, reportObservationInterval); err != nil {
			return b.pressureContextError(err)
		}
	}
}

// No transaction or execution slot is held while waiting. All pauses in
// one task share a single budget, including admission for the final write.
func (b *dailyReportBudget) waitForRecovery(ctx context.Context) error {
	deadline := time.Now().Add(reportRecoveryWait)
	recoveryCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	// Once recovery starts, both sampling and calibration share this deadline.
	for waitDailyReportBudget(recoveryCtx, reportObservationInterval) == nil && time.Now().Before(deadline) {
		err := b.validationGate(recoveryCtx)
		if recoveryCtx.Err() != nil || !time.Now().Before(deadline) {
			break
		}
		if !errors.Is(err, model.ErrDailyReportResourcePressure) || (!b.recovering && !b.calibrating) {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return b.pressureContextError(err)
	}
	logDailyReportPressure("daily report recovery wait expired", b.pauseReasons)
	return model.ErrDailyReportResourcePressure
}

func (b *dailyReportBudget) validationGate(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return b.pressureContextError(err)
	}
	decision := b.admission(ctx)
	wasRecovering := b.recovering
	b.calibrating = decision.calibrating
	b.recovering = decision.recovering
	b.pauseReasons = decision.reasons
	if err := ctx.Err(); err != nil {
		return b.pressureContextError(err)
	}
	if decision.calibrating {
		b.speed.last = decision.at
		return model.ErrDailyReportResourcePressure
	}
	b.speed.advance(decision, reportInitialWriteRate, reportMaxWriteRate)
	paused := decision.pressure == reportPause
	if paused && (!b.pressure || wasRecovering && !decision.recovering) {
		logDailyReportPressure("daily report yielded to resource pressure", b.pauseReasons)
	} else if !paused && b.pressure {
		common.SysLog("daily report resumed after resource pressure")
	}
	b.pressure = paused
	if paused {
		b.speed.rate, b.speed.healthy = reportInitialWriteRate, 0
		return model.ErrDailyReportResourcePressure
	}
	return nil
}

func logDailyReportPressure(message string, reasons []string) {
	if len(reasons) > 0 {
		message += " | " + strings.Join(reasons, " | ")
	}
	common.SysLog(message)
}

func (b *dailyReportBudget) pressureContextError(err error) error {
	if b.pressure && errors.Is(err, context.DeadlineExceeded) {
		return model.ErrDailyReportResourcePressure
	}
	return err
}

func (b *dailyReportBudget) pace(ctx context.Context, rows int) error {
	if err := waitDailyReportBudget(ctx, time.Until(b.nextWriteAt)); err != nil {
		return b.pressureContextError(err)
	}
	for {
		if err := b.gate(ctx); err != nil {
			return err
		}
		delay := b.claimWrite(rows, b.writeRate())
		if delay <= 0 {
			return nil
		}
		if err := waitDailyReportBudget(ctx, delay); err != nil {
			return b.pressureContextError(err)
		}
	}
}

func (b *dailyReportBudget) writeRate() int {
	return max(reportInitialWriteRate, b.speed.rate)
}

func waitDailyReportBudget(ctx context.Context, duration time.Duration) error {
	if duration <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return ctx.Err()
	}
}
