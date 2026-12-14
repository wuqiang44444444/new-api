package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

type dailyReportResumableWorkKey struct{}
type dailyReportCleanupWorkKey struct{}
type billingReportCleanupWorkKey struct{}

const (
	billingCleanupRowsPerSecond = 2000
	reportInitialWriteRate      = 25
	reportMaxWriteRate          = 800
	reportRecoveryWait          = 10 * time.Second
)

type dailyReportBudget struct {
	localUnpaced       bool
	deletedLines       int64
	cleanupBatches     int64
	cleanupTimings     model.BillingReportCleanupBatch
	admission          func(context.Context) reportAdmissionDecision
	speed              adaptiveReportRate
	nextWriteAt        time.Time
	nextBatchAt        time.Time
	pressure           bool
	comparisonInterval time.Duration
	reviewWait         time.Duration
	calibrating        bool
	recovering         bool
	recoveryWaitUsed   bool
	cleanupChecked     bool
	cleanupIdle        bool
	cleanupDeferred    []string
	pauseReasons       []string
}

var lastReportBudget struct {
	sync.Mutex
	db          *gorm.DB
	nextWriteAt time.Time
}

func (b *dailyReportBudget) withWorkerContext(ctx context.Context) context.Context {
	ctx = model.WithBillingReportCleanupBudget(ctx, model.BillingReportCleanupBatchSize, b.recordBillingCleanup)
	ctx = model.WithDailyReportWorkerBudget(ctx, b.gate, b.pace)
	ctx = model.WithDailyReportValidationGate(ctx, b.validationGate)
	ctx = model.WithComparisonAdmission(ctx, b.admitComparison)
	return model.WithDailyReportBatchExecutor(ctx, b.execute)
}

func (b *dailyReportBudget) recordBillingCleanup(batch model.BillingReportCleanupBatch) {
	b.deletedLines += batch.Rows
	b.cleanupBatches++
	b.cleanupTimings.Selection += batch.Selection
	b.cleanupTimings.QuotaWait += batch.QuotaWait
	b.cleanupTimings.SlotWait += batch.SlotWait
	b.cleanupTimings.Delete += batch.Delete
}

func (b *dailyReportBudget) finish() {
	if b.deletedLines > 0 {
		common.SysLog(fmt.Sprintf("billing report cleanup committed_detail_rows=%d batches=%d select_ms=%d quota_wait_ms=%d slot_wait_ms=%d delete_commit_ms=%d", b.deletedLines, b.cleanupBatches, b.cleanupTimings.Selection.Milliseconds(), b.cleanupTimings.QuotaWait.Milliseconds(), b.cleanupTimings.SlotWait.Milliseconds(), b.cleanupTimings.Delete.Milliseconds()))
	} else if b.cleanupChecked {
		logDailyReportPressure(fmt.Sprintf("billing report cleanup committed_detail_rows=0 batches=%d", b.cleanupBatches), b.cleanupDeferred)
	}
	lastReportBudget.Lock()
	defer lastReportBudget.Unlock()
	lastReportBudget.db = model.DB
	lastReportBudget.nextWriteAt = b.nextWriteAt
}

func newDailyReportBudget(ctx context.Context) (*dailyReportBudget, error) {
	sample, err := model.DailyReportDatabaseSampler(ctx)
	if err != nil {
		return nil, err
	}
	budget := &dailyReportBudget{
		localUnpaced: skipDailyReportResourceBudget(),
		admission:    func(ctx context.Context) reportAdmissionDecision { return checkReportAdmission(ctx, sample) },
	}
	lastReportBudget.Lock()
	defer lastReportBudget.Unlock()
	if lastReportBudget.db == model.DB {
		budget.nextWriteAt = lastReportBudget.nextWriteAt
	}
	return budget, nil
}

func (b *dailyReportBudget) gate(ctx context.Context) error {
	if cleanup, _ := ctx.Value(dailyReportCleanupWorkKey{}).(bool); cleanup {
		first := !b.cleanupChecked
		b.cleanupChecked = true
		err := b.validationGate(ctx)
		// The first sample after an idle scheduler interval is reduce-only:
		// there is no recent pool delta. Give it one fresh observation without
		// holding a transaction. Once work starts, always yield immediately.
		if first && errors.Is(err, model.ErrDailyReportResourcePressure) && !b.pressure && !b.calibrating && !b.recovering {
			return b.waitForRecovery(ctx)
		}
		return err
	}
	resumable, _ := ctx.Value(dailyReportResumableWorkKey{}).(bool)
	for {
		err := b.validationGate(ctx)
		if !errors.Is(err, model.ErrDailyReportResourcePressure) || ctx.Err() != nil {
			return err
		}
		if resume := model.BillingReviewResume(ctx); resume != nil {
			return b.waitForReview(ctx, resume)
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
// one review share a single budget, including admission for the final write.
func (b *dailyReportBudget) waitForReview(ctx context.Context, resume func(context.Context) error) error {
	started := time.Now()
	remaining := 5*time.Minute - b.reviewWait
	if remaining <= 0 {
		return model.ErrDailyReportResourcePressure
	}
	wait, cancel := context.WithTimeout(ctx, remaining)
	defer cancel()
	defer func() { b.reviewWait += time.Since(started) }()
	for {
		if err := waitDailyReportBudget(wait, reportObservationInterval); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return model.ErrDailyReportResourcePressure
		}
		err := b.validationGate(wait)
		if errors.Is(err, model.ErrDailyReportResourcePressure) {
			continue
		}
		if err != nil {
			return err
		}
		return resume(ctx)
	}
}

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
	if b.unpacedBuild(ctx) {
		return ctx.Err()
	}
	decision := b.admission(ctx)
	wasRecovering := b.recovering
	if pages, comparison := model.BillingComparisonRead(ctx); comparison {
		// Include requests between pages and on peer gateways. Leave room
		// for foreground work without requiring a zero-traffic window.
		switch {
		case decision.pressure == reportReduce:
			b.comparisonInterval = reducedComparisonInterval
		case pages > 0 && !decision.foregroundStillIdle(common.CurrentReportForeground()):
			// Reserve most of the eight-minute snapshot for actual work
			// on large days. Real pressure always takes precedence.
			b.comparisonInterval = min(75*time.Millisecond, 3*time.Minute/time.Duration(pages))
		default:
			b.comparisonInterval = 0
		}
	}
	b.calibrating = decision.calibrating
	b.recovering = decision.recovering
	b.pauseReasons = decision.reasons
	if err := ctx.Err(); err != nil {
		return b.pressureContextError(err)
	}
	billingCleanup, _ := ctx.Value(billingReportCleanupWorkKey{}).(bool)
	if decision.calibrating {
		if billingCleanup {
			b.cleanupDeferred = []string{"source=admission trigger=calibration"}
		} else {
			b.speed.last = decision.at
		}
		return model.ErrDailyReportResourcePressure
	}
	cleanup, _ := ctx.Value(dailyReportCleanupWorkKey{}).(bool)
	if billingCleanup {
		live := common.CurrentReportForeground()
		completions := live.Operations[common.ReportForegroundRequest].Completed - decision.localCompleted
		arrivals := completions + live.Active - decision.localActive
		activeRequestSpike := live.Active >= max(10, 2*decision.localActive)
		if decision.cleanupBurst || activeRequestSpike ||
			reportCleanupSurge(decision.localArrivalRate, arrivals, time.Since(decision.at)) {
			decision.pressure = reportPause
			b.pauseReasons = append(append([]string(nil), decision.reasons...), "source=foreground trigger=cleanup_request_surge")
		}
		b.cleanupIdle = decision.pressure == reportHealthy && decision.foregroundStillIdle(live)
		if decision.pressure == reportPause {
			b.cleanupDeferred = b.pauseReasons
		}
	} else {
		b.speed.advance(decision, reportInitialWriteRate, reportMaxWriteRate)
	}
	paused := decision.pressure == reportPause
	if paused && (!b.pressure || wasRecovering && !decision.recovering) {
		logDailyReportPressure("daily report yielded to resource pressure", b.pauseReasons)
	} else if !paused && b.pressure {
		common.SysLog("daily report resumed after resource pressure")
	}
	b.pressure = paused
	if paused || (cleanup && !billingCleanup && decision.pressure == reportReduce) {
		if !billingCleanup {
			b.speed.rate, b.speed.healthy = reportInitialWriteRate, 0
		}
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

func (b *dailyReportBudget) unpacedBuild(ctx context.Context) bool {
	cleanup, _ := ctx.Value(billingReportCleanupWorkKey{}).(bool)
	return b.localUnpaced && !cleanup
}

func (b *dailyReportBudget) pace(ctx context.Context, rows int) error {
	if b.unpacedBuild(ctx) {
		return b.gate(ctx)
	}
	billing, _ := ctx.Value(billingReportCleanupWorkKey{}).(bool)
	cleanup, _ := ctx.Value(dailyReportCleanupWorkKey{}).(bool)
	if !cleanup {
		if err := waitDailyReportBudget(ctx, time.Until(b.nextWriteAt)); err != nil {
			return b.pressureContextError(err)
		}
	}
	for {
		if err := b.gate(ctx); err != nil {
			return err
		}
		delay := time.Until(b.nextWriteAt)
		if delay <= 0 || billing && b.cleanupIdle {
			break
		}
		if err := waitDailyReportBudget(ctx, delay); err != nil {
			return b.pressureContextError(err)
		}
	}
	rate := max(reportInitialWriteRate, b.speed.rate)
	if billing {
		rate = billingCleanupRowsPerSecond
	}
	// Keep the last grant even when idle so arriving traffic gets paced immediately.
	b.nextWriteAt = time.Now().Add(time.Duration(rows) * time.Second / time.Duration(rate))
	return nil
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

func (d reportAdmissionDecision) foregroundStillIdle(live common.ReportForegroundSnapshot) bool {
	return d.idle && live.Active == 0 && live.Operations[common.ReportForegroundRequest].Completed == d.localCompleted
}

func (b *dailyReportBudget) canContinueBillingCleanup(ctx context.Context) bool {
	if ctx.Err() != nil {
		return false
	}
	d := b.admission(ctx)
	// The periodic quiet baseline also blocks actual deletes in the next pass.
	// It does not require an extra minute between two otherwise idle windows.
	return ctx.Err() == nil && !d.cleanupBurst && (d.pressure == reportHealthy || d.quietBaselineOnly) && d.foregroundStillIdle(common.CurrentReportForeground())
}

const reducedComparisonInterval = 100 * time.Millisecond

func (b *dailyReportBudget) admitComparison(ctx context.Context, pages int64, limit time.Duration) error {
	if pages <= int64(limit/reducedComparisonInterval) || b.unpacedBuild(ctx) {
		return ctx.Err()
	}
	first := b.admission(ctx)
	if first.pressure == reportHealthy {
		return nil
	}
	if first.pressure == reportPause {
		return model.ErrDailyReportResourcePressure
	}
	if err := waitDailyReportBudget(ctx, reportObservationInterval); err != nil {
		return err
	}
	second := b.admission(ctx)
	if second.pressure == reportPause || second.pressure == reportReduce && second.at.After(first.at) {
		return model.ErrDailyReportResourcePressure
	}
	return nil
}
