package service

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

var errReportBatchDeferred = errors.New("report execution slot yielded before SQL")

const (
	reportExecutionLeaseTTL = 15 * time.Second
	reportBatchMaxTime      = 5 * time.Second
	reportBatchStopGrace    = 2 * time.Second
)

var reportExecutionSlot = struct {
	sync.Mutex
	owner         string
	db            *gorm.DB
	expires       time.Time
	drainingUntil time.Time
}{owner: common.GetUUID()}

// Serialize heavy database batches locally and keep the same short-lived
// owner across processes sharing the system task database.
func executeSharedReportBatch(ctx context.Context, gate func(context.Context) error, run func(context.Context) error) error {
	return executeSharedReportBatchWithin(ctx, gate, reportBatchMaxTime, run)
}

func executeSharedReportBatchWithin(ctx context.Context, gate func(context.Context) error, limit time.Duration, run func(context.Context) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !reportExecutionSlot.TryLock() {
		return errReportBatchDeferred
	}
	defer reportExecutionSlot.Unlock()
	if reportExecutionSlot.db == model.DB && time.Now().Before(reportExecutionSlot.drainingUntil) {
		return errReportBatchDeferred
	}
	if err := gate(ctx); err != nil {
		if errors.Is(err, model.ErrDailyReportResourcePressure) {
			return errReportBatchDeferred
		}
		return err
	}
	now := time.Now()
	if reportExecutionSlot.db != model.DB || !now.Add(limit+reportBatchStopGrace).Before(reportExecutionSlot.expires) {
		leaseCtx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
		ok, err := model.RenewReportExecutionLease(leaseCtx, reportExecutionSlot.owner, now, reportExecutionLeaseTTL)
		cancel()
		if err != nil || !ok {
			return errReportBatchDeferred
		}
		reportExecutionSlot.db = model.DB
		reportExecutionSlot.expires = time.Unix(now.Add(reportExecutionLeaseTTL).Unix(), 0)
		reportExecutionSlot.drainingUntil = time.Time{}
	}
	if err := gate(ctx); err != nil {
		if errors.Is(err, model.ErrDailyReportResourcePressure) {
			return errReportBatchDeferred
		}
		return err
	}
	// Admission can spend lease time. Never start a batch whose full window
	// and cancellation reserve no longer fit in this owner's lease.
	deadline := time.Now().Add(limit)
	if !deadline.Add(reportBatchStopGrace).Before(reportExecutionSlot.expires) {
		return errReportBatchDeferred
	}
	batchCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	if err := batchCtx.Err(); err != nil {
		return err
	}
	err := run(batchCtx)
	if batchCtx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		// pgx can report cancellation before the server finishes processing it.
		reportExecutionSlot.drainingUntil = time.Now().Add(reportBatchStopGrace)
	}
	return err
}

func (b *dailyReportBudget) execute(ctx context.Context, allowPark bool, run func(context.Context) error) error {
	resumable, _ := ctx.Value(dailyReportResumableWorkKey{}).(bool)
	pages, comparison := model.BillingComparisonRead(ctx)
	if (allowPark && resumable) || comparison {
		if err := waitDailyReportBudget(ctx, time.Until(b.nextBatchAt)); err != nil {
			return b.pressureContextError(err)
		}
	}
	if comparison {
		// Yield outside the shared slot while online settlement or log writes
		// are still in flight. Cap the wait even under a continuous write stream.
		// In a snapshot the normal page spacing already uses up to three
		// minutes. Bound additional yielding to one minute across both scans.
		extra := 20 * time.Millisecond
		if !allowPark && pages > 0 {
			extra = min(extra, time.Minute/time.Duration(pages))
		}
		for ; extra >= 2*time.Millisecond && common.ReportWriteActive(); extra -= 2 * time.Millisecond {
			if err := waitDailyReportBudget(ctx, 2*time.Millisecond); err != nil {
				return b.pressureContextError(err)
			}
		}
	}
	limit := model.DailyReportBatchLimit(ctx)
	if limit == 0 {
		limit = reportBatchMaxTime
	}
	if b.unpacedBuild(ctx) {
		if err := b.validationGate(ctx); err != nil {
			return err
		}
		batch, cancel := context.WithTimeout(ctx, limit)
		defer cancel()
		return run(batch)
	}
	for {
		err := executeSharedReportBatchWithin(ctx, b.validationGate, limit, func(ctx context.Context) error {
			started := time.Now()
			err := run(ctx)
			if comparison {
				// Release the slot before the next read waits. The snapshot
				// deadline still bounds the entire comparison.
				b.nextBatchAt = time.Now().Add(b.comparisonInterval)
			} else if allowPark && resumable {
				// Yield in proportion to database occupancy. Reads and wide
				// writes both slow down when the foreground budget shrinks.
				elapsed := time.Since(started)
				rate := max(reportInitialWriteRate, b.speed.rate)
				b.nextBatchAt = time.Now().Add(min(250*time.Millisecond, elapsed*time.Duration(2*reportInitialWriteRate)/time.Duration(rate)))
			}
			return err
		})
		if !errors.Is(err, errReportBatchDeferred) {
			return err
		}
		// Periodic calibration can start during the pacing delay, after
		// the pre-read gate. Guard reads own no snapshot. Wait outside
		// the slot, then retry admission for the same unread page.
		if resume := model.BillingReviewResume(ctx); allowPark && resume != nil {
			if err := b.waitForReview(ctx, resume); err != nil {
				return err
			}
			continue
		}
		if comparison && allowPark && b.calibrating {
			if err := b.gate(ctx); err != nil {
				return err
			}
			continue
		}
		if !allowPark || !resumable {
			if billing, _ := ctx.Value(billingReportCleanupWorkKey{}).(bool); billing && !b.calibrating && !b.pressure {
				b.cleanupDeferred = []string{"source=execution_slot trigger=batch_deferred"}
			}
			return model.ErrDailyReportResourcePressure
		}
		if err := waitDailyReportBudget(ctx, 100*time.Millisecond); err != nil {
			return b.pressureContextError(err)
		}
	}
}
