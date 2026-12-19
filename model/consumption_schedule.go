package model

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
)

// Singleton schedule cursor. Only successful publication can move NextDay.
// A retryable hole must never move this cursor past the unfinished date.
type consumptionProgress struct {
	ID                int `gorm:"primaryKey;autoIncrement:false"`
	FirstDay, NextDay int64
	PendingDay        int64
	PendingSource     int
	PendingID         int64
}

func (w consumptionWorker) progress(ctx context.Context, now int64) (consumptionProgress, error) {
	var progress consumptionProgress
	err := w.batch(ctx, 0, func(ctx context.Context) error {
		return usageReportMainDB(ctx).WithContext(ctx).Where("id=1").Limit(1).Find(&progress).Error
	})
	if err != nil || progress.ID != 0 {
		return progress, err
	}
	first := consumptionDate(now)
	for _, source := range []struct {
		table  any
		column string
		logs   bool
	}{
		{&Log{}, "created_at", true}, {&Setup{}, "initialized_at", false}, {&Task{}, "submit_time", false}, {&Task{}, "finish_time", false},
		{&BatchJob{}, "created_at", false}, {&ArkPrefixCache{}, "created_at", false},
		{&ArkPrefixCacheHour{}, "hour_start", false}, {&monthArchiveRoute{}, "month", true},
	} {
		err = w.batch(ctx, 0, func(ctx context.Context) error {
			db := usageReportMainDB(ctx)
			if source.logs {
				db = usageReportLogDB(ctx)
			}
			db = db.WithContext(ctx)
			if _, archive := source.table.(*monthArchiveRoute); archive {
				if db.Dialector.Name() != "postgres" {
					return nil
				}
				var exists bool
				if err := db.Raw("SELECT to_regclass('public.month_archive_routes') IS NOT NULL").Scan(&exists).Error; err != nil || !exists {
					return err
				}
				db = archiveRouteScope(db, "logs")
			}
			var dates []int64
			if err := db.Model(source.table).Where(source.column+">0").Order(source.column).Limit(1).Pluck(source.column, &dates).Error; err != nil {
				return err
			}
			if len(dates) > 0 {
				first = min(first, consumptionDate(dates[0]))
			}
			return nil
		})
		if err != nil {
			return progress, err
		}
	}
	if first <= 0 {
		return progress, errConsumptionEvidence
	}
	progress = consumptionProgress{ID: 1, FirstDay: first, NextDay: first}
	err = w.commit(ctx, UsageReportTaskType, first, 1, func(tx *gorm.DB, _ consumptionDay) error { return tx.Create(&progress).Error })
	return progress, err
}

// One normal scheduler pass. Give registered completions a bounded page,
// then use the existing day selector (yesterday before historical holes).
func RunConsumptionPass(ctx context.Context, task, runner string, now int64, window time.Duration) error {
	// Include time waiting for admission and partition preparation.
	started := time.Now()
	w := consumptionWorker{task, runner}
	p, err := w.progress(ctx, now)
	if err != nil {
		return err
	}
	head, err := w.nextDue(ctx, p.NextDay, now)
	if err != nil {
		return err
	}
	if head.Day != consumptionDate(now)-billingReportDaySeconds {
		if err = w.resumeOpen(ctx, p); err != nil {
			return err
		}
	}
	// Yesterday, due supplements and pending completions retain priority.
	if head.Day == 0 {
		due := consumptionDate(now-dailyReportCloseDelay) + billingReportDaySeconds + dailyReportCloseDelay
		deadline := started.Add(min(window, time.Duration(due-now)*time.Second))
		if handled, e := w.runRebuild(ctx, deadline); handled || e != nil {
			return e
		}
		head, err = w.nextHistory(ctx, p.NextDay, now, 0)
		if err != nil {
			return err
		}
	}
	if head.Day == 0 && p.NextDay < consumptionDate(now) {
		return w.advanceProgress(ctx, &p, p.NextDay)
	}
	// One wait-list page per invocation. Only published days may lead to
	// another selection, under this same budget and task lease.
	deadline := started.Add(window)
	var partitionErr error
	for head.Day != 0 {
		if usageReportMainDB(ctx).Dialector.Name() == "postgres" {
			err = w.batch(ctx, 1, func(ctx context.Context) error {
				return ensureConsumptionMonth(usageReportMainDB(ctx).WithContext(ctx), head.Day, func() bool { return ctx.Err() == nil })
			})
			// A conflicting historical leaf must not create a checkpoint or
			// advance NextDay. Permit one healthy date under the same budget.
			if errors.Is(err, errConsumptionPartition) && partitionErr == nil && head.PublishedAt == 0 &&
				head.Day < consumptionDate(now)-billingReportDaySeconds && time.Now().Before(deadline) {
				partitionErr = err
				head, err = w.nextHistory(ctx, p.NextDay, now, naturalMonthStartAt(head.Day))
				if err != nil || head.Day == 0 || !time.Now().Before(deadline) {
					return errors.Join(partitionErr, err)
				}
				continue
			}
			if err != nil {
				return err
			}
		}
		if err = w.buildDay(ctx, head, now, started, readConsumptionPage); err != nil {
			return err
		}
		if head.PublishedAt == 0 {
			if err = w.advanceProgress(ctx, &p, head.Day); err != nil {
				return err
			}
		}
		if partitionErr != nil || head.Day == consumptionDate(now)-billingReportDaySeconds || !time.Now().Before(deadline) {
			return partitionErr
		}
		elapsed := int64(time.Since(started) / time.Second)
		if consumptionDate(now+elapsed-dailyReportCloseDelay) != consumptionDate(now-dailyReportCloseDelay) {
			return nil
		}
		now += elapsed
		started = started.Add(time.Duration(elapsed) * time.Second)
		head, err = w.next(ctx, p.NextDay, now)
		if err != nil || !time.Now().Before(deadline) {
			return err
		}
	}
	return nil
}

func (w consumptionWorker) advanceProgress(ctx context.Context, p *consumptionProgress, day int64) error {
	return w.commit(ctx, UsageReportTaskType, day, 1, func(tx *gorm.DB, current consumptionDay) error {
		if current.PublishedAt == 0 {
			return nil
		}
		next := p.NextDay
		var contiguous []int64
		if err := tx.Model(&consumptionDay{}).Where("day>=? AND published_at>0", next).Order("day").Limit(dailyReportReadBatchSize(ctx, 500)).Pluck("day", &contiguous).Error; err != nil {
			return err
		}
		for _, d := range contiguous {
			if d != next {
				break
			}
			next += billingReportDaySeconds
		}
		if next == p.NextDay {
			return nil
		}
		return tx.Model(p).Where("next_day=?", p.NextDay).Update("next_day", next).Error
	})
}

func (w consumptionWorker) resumeOpen(ctx context.Context, p consumptionProgress) error {
	var items []consumptionOpen
	err := w.batch(ctx, 0, func(ctx context.Context) error {
		db := usageReportMainDB(ctx).WithContext(ctx)
		var next consumptionOpen
		q := db.Where("(day,source,identity_id)>(?,?,?) AND EXISTS (SELECT 1 FROM consumption_days d WHERE d.day=consumption_opens.day AND d.published_at>0)", p.PendingDay, p.PendingSource, p.PendingID).Order("day,source,identity_id").Limit(1).Find(&next)
		if q.Error != nil || q.RowsAffected == 0 {
			return q.Error
		}
		return db.Where("day=? AND source=? AND identity_id>=?", next.Day, next.Source, next.IdentityID).Order("identity_id").Limit(dailyReportWriteBatchSize(ctx, dailyReportReadBatchSize(ctx, 500))).Find(&items).Error
	})
	if err != nil {
		return err
	}
	var last consumptionOpen
	if len(items) > 0 {
		last = items[len(items)-1]
		if last.Source == consumptionLogs {
			err = w.receipts(ctx, last.Day, items)
		} else if last.Source == consumptionBatches {
			err = w.refreshBatch(ctx, last.Day, items)
		} else {
			ids := make([]int64, len(items))
			for i, item := range items {
				ids[i] = item.SourceID
			}
			err = w.refreshOpen(ctx, consumptionDay{Day: last.Day, Source: last.Source}, ids)
		}
		if err != nil && stopConsumptionPass(ctx, err) {
			return err
		}
	} else if p.PendingDay == 0 {
		return nil
	}
	// Rotate past a local failure. The actual pending item stays open.
	return errors.Join(err, w.commit(ctx, UsageReportTaskType, p.PendingDay, 1, func(tx *gorm.DB, _ consumptionDay) error {
		return tx.Model(&p).Updates(map[string]any{"pending_day": last.Day, "pending_source": last.Source, "pending_id": last.IdentityID}).Error
	}))
}

func (w consumptionWorker) refreshOpen(ctx context.Context, h consumptionDay, ids []int64) error {
	var page consumptionPage
	err := w.batch(ctx, 0, func(ctx context.Context) error {
		db := usageReportMainDB(ctx).WithContext(ctx)
		switch h.Source {
		case consumptionTasks:
			var tasks []consumptionTaskRow
			if err := db.Model(&Task{}).Select(consumptionTaskColumns).Where("id IN ?", ids).Find(&tasks).Error; err != nil {
				return err
			}
			return readConsumptionTasks(ctx, h, tasks, &page)
		case consumptionHours:
			return readConsumptionHours(db, h, ids, &page)
		}
		return errConsumptionEvidence
	})
	if err != nil {
		return err
	}
	return w.completePage(ctx, h.Day, h.Source, page.Rows, page.Exceptions)
}

func ConsumptionDiagnostics(ctx context.Context) (map[string]int64, error) {
	var p consumptionProgress
	db := DB.WithContext(ctx)
	if err := db.Where("id=1").Limit(1).Find(&p).Error; err != nil {
		return nil, err
	}
	var published, retrying int64
	if err := db.Model(&consumptionDay{}).Where("published_at>0").Count(&published).Error; err != nil {
		return nil, err
	}
	if err := db.Model(&consumptionDay{}).Where("retry_at>0").Count(&retrying).Error; err != nil {
		return nil, err
	}
	return map[string]int64{"first_day": p.FirstDay, "next_day": p.NextDay, "published_days": published, "retrying_days": retrying}, nil
}
