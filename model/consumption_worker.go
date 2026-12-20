package model

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const consumptionSupplementDelay = 2*billingReportDaySeconds + dailyReportCloseDelay

const (
	consumptionLogs = 1 + iota
	consumptionTasks
	consumptionBatches
	consumptionSessions
	consumptionHours
)

func consumptionSourceMatches(source int, key any) bool {
	return source > 0 && consumptionSourceForKey(key) == source
}

func consumptionSourceForKey(key any) int {
	switch key {
	case "sync", "test":
		return consumptionLogs
	case "task":
		return consumptionTasks
	case "batch":
		return consumptionBatches
	case "session":
		return consumptionSessions
	case "storage":
		return consumptionHours
	}
	return 0
}

type consumptionCursor struct {
	At, RowID int64
	Reference string `gorm:"size:64"`
}

type consumptionDay struct {
	Day                  int64 `gorm:"primaryKey;autoIncrement:false"`
	Source               int
	Cursor               consumptionCursor `gorm:"embedded"`
	RetryAt, PublishedAt int64
	FirstNonLogAt        int64
}

type consumptionPage struct {
	Rows       []consumptionFact
	Exceptions []consumptionException
	Next       consumptionCursor
	Done       bool
	writeGrant int
}

type consumptionWorker struct {
	taskID, runnerID string
}

// Only the existing scheduled worker may supply the source, budget and
// heartbeat context. No direct DB, unpaced or foreground execution path.
func (w consumptionWorker) batch(ctx context.Context, writes int, run func(context.Context) error) error {
	src, ok := ctx.Value(usageReportSourceKey{}).(usageReportSource)
	gate, _ := ctx.Value(usageReportBatchGateKey{}).(func(context.Context) error)
	pace := reportWriteBudget(ctx).pace
	exec, _ := ctx.Value(dailyReportBatchExecutorKey{}).(func(context.Context, func(context.Context) error) error)
	if !ok || src.main == nil || src.logs == nil || w.taskID == "" || w.runnerID == "" || !lowPriorityDailyReport(ctx) || gate == nil || pace == nil || exec == nil {
		return ErrDailyReportDeferred
	}
	if BillingStatementsPaused() {
		return ErrBillingStatementMaintenanceActive
	}
	if writes > 0 {
		if writes > dailyReportWriteBatchSize(ctx, writes) {
			return ErrDailyReportDeferred
		}
		if err := beforeDailyReportWrite(ctx, writes); err != nil {
			return err
		}
	} else if err := usageReportBeforeBatch(ctx); err != nil {
		return err
	}
	return executeDailyReportBatch(ctx, func(ctx context.Context) error {
		if BillingStatementsPaused() {
			return ErrBillingStatementMaintenanceActive
		}
		ctx, cancel := withDailyReportReadDeadline(ctx)
		defer cancel()
		return run(ctx)
	})
}

// A page may carry more rows or issues than one write grant. Pace the excess
// in grants of the existing size first; never raise the limit.
func (w consumptionWorker) commit(ctx context.Context, kind string, day int64, n int, write func(*gorm.DB, consumptionDay) error) error {
	limit := dailyReportWriteBatchSize(ctx, max(1, n))
	for n > limit {
		if err := beforeDailyReportWrite(ctx, limit); err != nil {
			return err
		}
		n -= limit
	}
	return w.batch(ctx, max(1, n), func(ctx context.Context) error {
		return leasedReportTransaction(ctx, usageReportMainDB(ctx), kind, w.taskID, w.runnerID, func(tx *gorm.DB) error {
			var m BillingStatementMaintenance
			if err := lockForUpdate(tx).First(&m, billingStatementMaintenanceRowID).Error; err != nil {
				return err
			}
			if m.Enabled || BillingStatementsPaused() {
				return ErrBillingStatementMaintenanceActive
			}
			head := consumptionDay{Day: day, Source: consumptionLogs}
			if err := lockForUpdate(tx).Where("day = ?", day).Limit(1).Find(&head).Error; err != nil {
				return err
			}
			if err := write(tx, head); err != nil {
				return err
			}
			if BillingStatementsPaused() {
				return ErrBillingStatementMaintenanceActive
			}
			return tx.Statement.Context.Err()
		})
	})
}

// Scan only small day heads, in existing read batches. No 90-day cut-off.
// A day has exactly one cursor and retry time regardless of how it was found.
func (w consumptionWorker) next(ctx context.Context, first, now int64) (consumptionDay, error) {
	head, err := w.nextDue(ctx, first, now)
	if err != nil || head.Day != 0 {
		return head, err
	}
	return w.nextHistory(ctx, first, now, 0)
}

func (w consumptionWorker) nextDue(ctx context.Context, first, now int64) (consumptionDay, error) {
	today := consumptionDate(now)
	yesterday := today - billingReportDaySeconds
	if first <= 0 || consumptionDate(first) != first {
		return consumptionDay{}, errConsumptionEvidence
	}

	if first <= yesterday && now >= today+dailyReportCloseDelay {
		head := consumptionDay{Day: yesterday, Source: consumptionLogs}
		err := w.batch(ctx, 0, func(ctx context.Context) error {
			return usageReportMainDB(ctx).WithContext(ctx).Where("day = ?", yesterday).Limit(1).Find(&head).Error
		})
		if err != nil {
			return consumptionDay{}, err
		}
		if head.PublishedAt == 0 && head.Source != consumptionWithdrawn && head.RetryAt <= now {
			return head, nil
		}
	}
	var due consumptionDay
	err := w.batch(ctx, 0, func(ctx context.Context) error {
		return usageReportMainDB(ctx).WithContext(ctx).Where("published_at>0 AND source BETWEEN ? AND ? AND day<=? AND retry_at<=?", consumptionTasks, consumptionHours, now-consumptionSupplementDelay, now).Order("day").Limit(1).Find(&due).Error
	})
	return due, err
}

func (w consumptionWorker) nextHistory(ctx context.Context, first, now, skipMonth int64) (consumptionDay, error) {
	yesterday := consumptionDate(now) - billingReportDaySeconds
	recent := time.Unix(naturalMonthStartAt(yesterday), 0).In(UsageAnalyticsZone()).AddDate(0, -1, 0).Unix()
	// The current and previous month come before older history.
	for _, span := range [][2]int64{{max(first, recent), yesterday}, {first, min(recent, yesterday)}} {
		for day := span[0]; day < span[1]; {
			end := min(span[1], day+int64(dailyReportReadBatchSize(ctx, 500))*billingReportDaySeconds)
			if skipMonth > 0 {
				if day < skipMonth {
					end = min(end, skipMonth)
				} else if naturalMonthStartAt(day) == skipMonth {
					day = time.Unix(skipMonth, 0).In(UsageAnalyticsZone()).AddDate(0, 1, 0).Unix()
					continue
				}
			}
			var heads []consumptionDay
			err := w.batch(ctx, 0, func(ctx context.Context) error {
				return usageReportMainDB(ctx).WithContext(ctx).Where("day >= ? AND day < ?", day, end).Order("day").Find(&heads).Error
			})
			if err != nil {
				return consumptionDay{}, err
			}
			for _, head := range heads {
				if head.Day != day {
					break
				}
				if head.PublishedAt == 0 && head.Source != consumptionWithdrawn && head.RetryAt <= now {
					return head, nil
				}
				day += billingReportDaySeconds
			}
			if day < end {
				return consumptionDay{Day: day, Source: consumptionLogs}, nil
			}
		}
	}
	return consumptionDay{}, nil
}

func stopConsumptionPass(ctx context.Context, err error) bool {
	return ctx.Err() != nil || errors.Is(err, ErrSystemTaskLockLost) || errors.Is(err, ErrDailyReportResourcePressure) || errors.Is(err, ErrBillingStatementMaintenanceActive) || errors.Is(err, ErrDailyReportDeferred)
}

type consumptionRead func(context.Context, consumptionDay, int) (consumptionPage, error)

func (w consumptionWorker) buildDay(ctx context.Context, head consumptionDay, now int64, started time.Time, read consumptionRead) error {
	var err error
	fixedLimit := dailyReportWriteBatchSize(ctx, dailyReportReadBatchSize(ctx, 500))
	rate := reportWriteBudget(ctx).rate
	adaptive := !FastLocalConsumptionReports && rate != nil
	// An older day yields at a page boundary once another day becomes due.
	// Anchor the cutoff to the selection time, even if admission crosses 03:00.
	dueAt := consumptionDate(now-dailyReportCloseDelay) + billingReportDaySeconds + dailyReportCloseDelay
	deadline := started.Add(time.Duration(dueAt-now) * time.Second)
	older := head.Day < consumptionDate(now)-billingReportDaySeconds
	supplement := head.PublishedAt != 0
	for head.PublishedAt == 0 || supplement && head.Source <= consumptionHours {
		var page consumptionPage
		readAt := now
		err = w.batch(ctx, 0, func(ctx context.Context) error {
			var e error
			if older && !time.Now().Before(deadline) {
				return ErrDailyReportDeferred
			}
			readAt = now + int64(time.Since(started)/time.Second)
			limit := fixedLimit
			if adaptive {
				limit = adaptiveConsumptionPageSize(rate())
			}
			page, e = read(ctx, head, limit)
			if adaptive {
				page.writeGrant = limit
			}
			return e
		})
		if err == nil {
			head, err = w.publishPage(ctx, head, page, readAt)
		}
		if err == nil {
			continue
		}
		if stopConsumptionPass(ctx, err) {
			return err
		}
		deferred := w.commit(ctx, UsageReportTaskType, head.Day, 1, func(tx *gorm.DB, current consumptionDay) error {
			if current != head {
				return nil
			}
			current.RetryAt = max(now, common.GetTimestamp()) + int64(10*time.Minute/time.Second)
			return tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&current).Error
		})
		return errors.Join(err, deferred)
	}
	return nil
}

func (w consumptionWorker) publishPage(ctx context.Context, expected consumptionDay, page consumptionPage, now int64) (consumptionDay, error) {
	writes := len(page.Rows) + len(page.Exceptions)
	if page.writeGrant > 0 {
		// commit may split reservations, but the transaction still writes the whole page.
		if writes > dailyReportReadPageLimit {
			return expected, errConsumptionEvidence
		}
		budget := reportWriteBudget(ctx)
		budget.pageGrant = page.writeGrant
		ctx = context.WithValue(ctx, dailyReportWriteBudgetKey{}, budget)
	}
	next := expected
	err := w.commit(ctx, UsageReportTaskType, expected.Day, writes, func(tx *gorm.DB, head consumptionDay) error {
		if head != expected || head.PublishedAt != 0 && (head.Source < consumptionTasks || head.Source > consumptionHours || now < head.Day+consumptionSupplementDelay) || head.RetryAt > now || now < head.Day+billingReportDaySeconds+dailyReportCloseDelay {
			return ErrDailyReportDeferred
		}
		if !page.Done && head.Cursor == page.Next {
			return errConsumptionEvidence
		}
		c := consumptionChanges{day: head.Day, source: head.Source, exceptions: page.Exceptions}
		if err := c.write(tx, page.Rows); err != nil {
			return err
		}
		if head.Source == consumptionTasks && head.FirstNonLogAt == 0 {
			next.FirstNonLogAt = now
		}
		next.Cursor, next.RetryAt = page.Next, 0
		if page.Done {
			next.Cursor = consumptionCursor{}
			next.Source++
			if head.Source == consumptionHours && head.PublishedAt == 0 {
				next.PublishedAt = now
				if head.FirstNonLogAt < head.Day+consumptionSupplementDelay {
					next.Source = consumptionTasks
				}
			}
		}
		return tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&next).Error
	})
	if err != nil {
		return expected, err
	}
	return next, nil
}

func (w consumptionWorker) completePage(ctx context.Context, day int64, source int, rows []consumptionFact, issues []consumptionException) error {
	return w.commit(ctx, UsageReportTaskType, day, len(rows)+len(issues), func(tx *gorm.DB, head consumptionDay) error {
		if head.PublishedAt == 0 {
			return ErrDailyReportDeferred
		}
		c := consumptionChanges{day: day, source: source, pending: true, exceptions: issues}
		return c.write(tx, rows)
	})
}
