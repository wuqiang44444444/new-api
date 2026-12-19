package service

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
)

type monthArchiveHandler struct{}

func init() {
	RegisterSystemTaskHandler(monthArchiveHandler{})
	model.RegisterArchiveVerifier(startArchiveVerification)
}

// A single cold read may request many months. Never start another scan
// concurrently or let a caller hold a database connection waiting for one.
var archiveVerification sync.Mutex
var archiveRetryAfter time.Time

// Serialize digest checks with changes of the shared file. Only background
// workers wait on this lock. Merge pending requests by immutable receipt.
var archiveFileWork sync.Mutex
var archivePending = make(map[model.ArchiveReceipt]bool)
var archiveRunning bool

func startArchiveVerification(path string, receipts []model.ArchiveReceipt) {
	archiveVerification.Lock()
	defer archiveVerification.Unlock()
	if time.Now().Before(archiveRetryAfter) || path == "" || path != model.MonthArchivePath() {
		return
	}
	for _, r := range receipts {
		archivePending[r] = true
	}
	if archiveRunning {
		return
	}
	archiveRunning = true
	go func() {
		for {
			archiveFileWork.Lock()
			archiveVerification.Lock()
			batch := make([]model.ArchiveReceipt, 0, len(archivePending))
			for a := range archivePending {
				batch = append(batch, a)
			}
			clear(archivePending)
			archiveVerification.Unlock()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
			err := verifyColdReceipts(ctx, path, batch)
			cancel()
			archiveFileWork.Unlock()
			archiveVerification.Lock()
			for _, r := range batch {
				delete(archivePending, r)
			}
			if err != nil || len(archivePending) == 0 {
				archiveRunning = false
				if err != nil {
					archiveRetryAfter = time.Now().Add(time.Minute)
					clear(archivePending)
				}
				archiveVerification.Unlock()
				if err != nil {
					logger.LogWarn(ctx, "archive verification deferred, historical reads remain unavailable for unchecked receipts")
				}
				return
			}
			archiveVerification.Unlock()
		}
	}()
}

func verifyColdReceipts(ctx context.Context, path string, receipts []model.ArchiveReceipt) error {
	source, closeSource, err := model.OpenUsageReportSource(ctx)
	if err != nil {
		return err
	}
	defer closeSource()
	b, err := newDailyReportBudget(source)
	if err != nil {
		return err
	}
	defer b.finish()
	work, err := monthMaintenanceBudget(source, b)
	if err != nil {
		return err
	}
	return model.VerifyArchiveReceipts(work, path, receipts)
}

func (monthArchiveHandler) Type() string            { return model.MonthArchiveTaskType }
func (monthArchiveHandler) NewPayload() any         { return nil }
func (monthArchiveHandler) Interval() time.Duration { return 6 * time.Hour }
func (monthArchiveHandler) Enabled() bool {
	return model.DB != nil && model.DB == model.LOG_DB && common.UsingMainDatabase(common.DatabaseTypePostgreSQL) && model.MonthArchivePath() != ""
}
func (h monthArchiveHandler) Run(ctx context.Context, task *model.SystemTask, runner string) {
	var inventory model.ArchiveInventory
	status, message := model.SystemTaskStatusSucceeded, ""
	if h.Enabled() {
		err := runScheduledArchive(ctx, task.TaskID, runner, &inventory)
		if err != nil {
			status, message = model.SystemTaskStatusFailed, "month archive deferred, check coverage and restore evidence"
			logger.LogWarn(ctx, message)
		}
	}
	if err := model.FinishSystemTask(task.TaskID, runner, status, inventory, message); err != nil {
		logSystemTaskLockError(ctx, task, err)
	}
}
func runScheduledArchive(ctx context.Context, task, runner string, inventory *model.ArchiveInventory) error {
	if !archiveFileWork.TryLock() {
		return model.ErrDailyReportResourcePressure
	}
	defer archiveFileWork.Unlock()
	source, closeSource, err := model.OpenUsageReportSource(ctx)
	if err != nil {
		return err
	}
	defer closeSource()
	b, err := newDailyReportBudget(source)
	if err != nil {
		return err
	}
	defer b.finish()
	work, err := monthMaintenanceBudget(source, b)
	if err != nil {
		return err
	}
	path := model.MonthArchivePath()
	err = model.MaintainMonthArchives(work, path, task, runner)
	sample, cancel := context.WithTimeout(work, 2*time.Second)
	defer cancel()
	var readErr error
	*inventory, readErr = model.InspectArchiveInventory(sample, nil, path)
	if err != nil {
		return err
	}
	return readErr
}

func monthMaintenanceBudget(ctx context.Context, b *dailyReportBudget) (context.Context, error) {
	admit := func(ctx context.Context, wait time.Duration) error {
		limit := time.Now().Add(wait)
		for {
			err := b.validationGate(ctx)
			if !errors.Is(err, model.ErrDailyReportResourcePressure) || !time.Now().Before(limit) {
				return err
			}
			if err := waitDailyReportBudget(ctx, reportObservationInterval); err != nil {
				return err
			}
		}
	}
	// Initial calibration may coincide with live settlement traffic.
	// No slot, snapshot or DDL lock has been acquired: allow another
	// recovery window, still requiring consecutive healthy samples.
	if err := admit(ctx, 4*reportRecoveryWait); err != nil {
		return ctx, err
	}
	work := model.WithDailyReportBatchExecutor(ctx, func(c context.Context, run func(context.Context) error) error {
		for {
			err := executeSharedReportBatchWithin(c, b.validationGate, 2*time.Second, run)
			if !errors.Is(err, errReportBatchDeferred) {
				return err
			}
			if b.pressure || b.calibrating {
				if err := admit(c, 2*reportRecoveryWait); err != nil {
					return err
				}
				continue
			}
			if err := waitDailyReportBudget(c, 100*time.Millisecond); err != nil {
				return err
			}
		}
	})
	return work, nil
}
