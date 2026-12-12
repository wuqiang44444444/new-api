package model

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type billingReportRebuild struct {
	Start                   int64 `gorm:"primaryKey;autoIncrement:false"`
	RequestedAt             int64
	OriginalReplayVersion   int
	DetailProjectionVersion int
	RepairKind              string `gorm:"size:12"`
	ExpectedGeneration      string `gorm:"size:32"`
}

// RequestBillingReportRebuild records the date, not a new worker. The normal
// scheduler owns pressure checks, source reads and publication for this scope.
func RequestBillingReportRebuild(ctx context.Context, date string) error {
	day, err := time.ParseInLocation(time.DateOnly, date, UsageAnalyticsZone())
	if err != nil || day.Unix() <= 0 || day.After(time.Now()) {
		return common.NewMessage("Invalid billing report date")
	}
	return queueFullDailyReportRebuilds(DB.WithContext(ctx), []int64{day.Unix()}, time.Now().UnixNano(), true)
}

// Source discovery promotes an existing narrow request once. Explicit requests
// and newly saved receipts also invalidate a pending full rebuild's candidates.
func queueFullDailyReportRebuilds(db *gorm.DB, days []int64, requestedAt int64, refresh bool) error {
	if BillingStatementsPaused() {
		return ErrBillingStatementMaintenanceActive
	}
	if len(days) == 0 {
		return nil
	}
	slices.Sort(days)
	rows := make([]billingReportRebuild, 0, len(days))
	for _, day := range days {
		rows = append(rows, billingReportRebuild{Start: day, RequestedAt: requestedAt})
	}
	updates := map[string]any{
		"original_replay_version": 0, "detail_projection_version": 0, "repair_kind": "", "expected_generation": "",
	}
	conflict := clause.OnConflict{Columns: []clause.Column{{Name: "start"}}}
	if refresh {
		current := clause.Column{Table: clause.CurrentTable, Name: "requested_at"}
		updates["requested_at"] = gorm.Expr("CASE WHEN ? < ? THEN ? ELSE ? + 1 END", current, requestedAt, requestedAt, current)
		conflict.DoUpdates = clause.Assignments(updates)
		return db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Clauses(conflict).CreateInBatches(rows, 100).Error; err != nil {
				return err
			}
			return tx.Where("start IN ? AND repair_requested_at > 0", days).Delete(&dailyReportRetry{}).Error
		})
	}
	// Both writes share the caller's source-cursor transaction.
	conflict.DoNothing = true
	if err := db.Clauses(conflict).CreateInBatches(rows, 100).Error; err != nil {
		return err
	}
	updates["requested_at"] = gorm.Expr("CASE WHEN requested_at < ? THEN ? ELSE requested_at + 1 END", requestedAt, requestedAt)
	if err := db.Model(&billingReportRebuild{}).
		Where("start IN ? AND (original_replay_version > 0 OR COALESCE(repair_kind, '') <> '')", days).Updates(updates).Error; err != nil {
		return err
	}
	return db.Where("start IN ? AND repair_requested_at > 0", days).Delete(&dailyReportRetry{}).Error
}

// DailyReportRebuildRevision binds a worker pass to the request it selected.
type DailyReportRebuildRevision struct {
	RequestedAt        int64
	RepairKind         string
	ExpectedGeneration string
}

// DailyReportRebuildRevisions captures requests before building candidates.
func DailyReportRebuildRevisions(ctx context.Context, scopes []DailyReportScope) (map[int64]DailyReportRebuildRevision, error) {
	byDay := make(map[int64]DailyReportRebuildRevision, len(scopes))
	dates := make([]int64, 0, len(scopes))
	for _, scope := range scopes {
		if _, seen := byDay[scope.Start]; !seen {
			dates = append(dates, scope.Start)
			byDay[scope.Start] = DailyReportRebuildRevision{}
		}
	}
	if len(dates) == 0 {
		return byDay, nil
	}
	var rows []billingReportRebuild
	err := usageReportMainDB(ctx).WithContext(ctx).Select("start", "requested_at", "repair_kind", "expected_generation").Where("start IN ?", dates).Find(&rows).Error
	for _, row := range rows {
		byDay[row.Start] = DailyReportRebuildRevision{row.RequestedAt, row.RepairKind, row.ExpectedGeneration}
	}
	return byDay, err
}

// BillingReportCleanupBatchSize caps the detail rows in one old-generation delete.
const BillingReportCleanupBatchSize = 2000

// BillingReportCleanupBatch describes one committed detail deletion.
type BillingReportCleanupBatch struct {
	Rows                                   int64
	Selection, QuotaWait, SlotWait, Delete time.Duration
}

type billingReportCleanupBudget struct {
	limit     int
	committed func(BillingReportCleanupBatch)
}
type billingReportCleanupKey struct{}

// WithBillingReportCleanupBudget applies only to retired billing detail rows.
func WithBillingReportCleanupBudget(ctx context.Context, limit int, committed func(BillingReportCleanupBatch)) context.Context {
	return context.WithValue(ctx, billingReportCleanupKey{}, billingReportCleanupBudget{limit, committed})
}

func PruneBillingReportGenerations(ctx context.Context, now int64) (bool, error) {
	if BillingStatementsPaused() {
		return false, ErrBillingStatementMaintenanceActive
	}
	db := usageReportMainDB(ctx).WithContext(ctx)
	policy, hasBudget := ctx.Value(billingReportCleanupKey{}).(billingReportCleanupBudget)
	limit := dailyReportWriteBatchSize(ctx, BillingReportCleanupBatchSize)
	if hasBudget {
		limit = min(BillingReportCleanupBatchSize, policy.limit)
	}
	if limit <= 0 {
		return false, nil
	}
	selectionStarted := time.Now()
	var row billingReportGeneration
	scanCtx, stopScan := context.WithTimeout(ctx, 3*time.Second)
	defer stopScan()
	eligible := func(db *gorm.DB) *gorm.DB {
		pinned := activeDailyReportExports(db).Select("1").Where("ref.generation = billing_report_generations.id")
		candidates := db.Model(&billingReportGeneration{})
		if run, ok := ctx.Value(dailyReportRunObservationKey{}).(dailyReportRunObservation); ok {
			candidates = candidates.Where("EXISTS (?)", db.Model(&SystemTaskLock{}).Select("1").
				Where("type = ? AND task_id = ? AND locked_by = ? AND locked_until >= ?", UsageReportTaskType, run.taskID, run.runnerID, common.GetTimestamp()))
		}
		return candidates.Where("published = ? OR retired_at IS NULL OR retired_at < ?", true, now-60).
			Where("NOT EXISTS (SELECT 1 FROM billing_report_heads head WHERE head.generation = billing_report_generations.id)").
			Where("NOT EXISTS (SELECT 1 FROM daily_report_stages stage WHERE stage.generation = billing_report_generations.id)").
			Where("NOT EXISTS (?)", pinned)
	}
	err := eligible(db.WithContext(scanCtx)).Order("published ASC, created_at ASC, id ASC").Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// Retire the reference before dropping any of its data, so a stale pinned
	// request fails closed instead of reading a partially cleaned generation.
	if row.Published {
		if err := beforeDailyReportWrite(ctx, 1); err != nil {
			return false, err
		}
		var marked bool
		writeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		err := db.WithContext(writeCtx).Transaction(func(tx *gorm.DB) error {
			// Export acceptance also locks this generation before binding its reference.
			var retired billingReportGeneration
			if err := lockForUpdate(tx).Where("id = ? AND published = ?", row.ID, true).Take(&retired).Error; errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			} else if err != nil {
				return err
			}
			if err := beforeDailyReportCleanupWrite(writeCtx, tx); err != nil {
				return err
			}
			var count int64
			if err := eligible(tx).Where("id = ?", row.ID).Count(&count).Error; err != nil || count == 0 {
				return err
			}
			update := tx.Model(&retired).Where("published = ?", true).
				Updates(map[string]any{"published": false, "retired_at": max(now, common.GetTimestamp())})
			marked = update.RowsAffected == 1
			return update.Error
		})
		return err == nil && marked, err
	}
	// Build this predicate at execution time, after waiting for the batch.
	stillUnused := func(tx *gorm.DB) *gorm.DB {
		return eligible(tx.Session(&gorm.Session{NewDB: true})).Select("1").Where("id = ? AND (published = ? OR published IS NULL)", row.ID, false)
	}
	var ids []int64
	if err := db.WithContext(scanCtx).Model(&billingReportLine{}).Where("generation = ?", row.ID).Order("source_id").Limit(limit).Pluck("source_id", &ids).Error; err != nil {
		return false, err
	}
	if len(ids) > 0 {
		batchStats := BillingReportCleanupBatch{Selection: time.Since(selectionStarted)}
		quotaStarted := time.Now()
		if err := beforeDailyReportWrite(ctx, len(ids)); err != nil {
			return false, err
		}
		// Pace outside the shared execution slot so exports can use it between deletes.
		batchStats.QuotaWait = time.Since(quotaStarted)
		slotStarted := time.Now()
		err := executeObservedDailyReportBatch(ctx, 3*time.Second, func(batch context.Context) error {
			batchStats.SlotWait = time.Since(slotStarted)
			sqlStarted := time.Now()
			defer func() { batchStats.Delete = time.Since(sqlStarted) }()
			db := db.WithContext(batch)
			// Pacing and slot admission can outlive the initial metadata observation.
			// Check references again in the deleting statement's database snapshot.
			result := db.Where("generation = ? AND source_id IN ?", row.ID, ids).Where("EXISTS (?)", stillUnused(db)).Delete(&billingReportLine{})
			batchStats.Rows = result.RowsAffected
			return result.Error
		})
		if err == nil && policy.committed != nil {
			policy.committed(batchStats)
		}
		return err == nil && batchStats.Rows > 0, err
	}
	for _, table := range []struct {
		model any
		key   string
	}{
		{&billingReportCustomerDay{}, "user_id"}, {&billingReportUpstreamDay{}, "channel_id"},
	} {
		var ids []int
		if err := db.WithContext(scanCtx).Model(table.model).Where("generation = ?", row.ID).Limit(dailyReportWriteBatchSize(ctx, 200)).Pluck(table.key, &ids).Error; err != nil {
			return false, err
		}
		if len(ids) > 0 {
			if err := beforeDailyReportWrite(ctx, len(ids)); err != nil {
				return false, err
			}
			writeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			write := db.WithContext(writeCtx)
			result := write.Where("generation = ? AND "+table.key+" IN ?", row.ID, ids).Where("EXISTS (?)", stillUnused(write)).Delete(table.model)
			return result.RowsAffected > 0, result.Error
		}
	}
	if pruned, err := pruneDailyReportPayload(ctx, db.Scopes(func(tx *gorm.DB) *gorm.DB { return tx.Where("EXISTS (?)", stillUnused(tx)) }), row.ID); err != nil || pruned {
		return pruned, err
	}
	if err := beforeDailyReportWrite(ctx, 2); err != nil {
		return false, err
	}
	writeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var removed bool
	err = db.WithContext(writeCtx).Transaction(func(tx *gorm.DB) error {
		var unused billingReportGeneration
		err := lockForUpdate(eligible(tx)).Where("id = ? AND (published = ? OR published IS NULL)", row.ID, false).Take(&unused).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := tx.Where("generation = ?", row.ID).Delete(&dailyReportExportReference{}).Error; err != nil {
			return err
		}
		result := tx.Delete(&unused)
		removed = result.RowsAffected == 1
		return result.Error
	})
	return err == nil && removed, err
}

// A bounded append cursor discovers historical rows even when their created_at
// predates the periodic lookback. The small overlap covers out-of-order commits.
type billingReportSourceCursor struct {
	ID                      int `gorm:"primaryKey;autoIncrement:false"`
	UpperLogID              int64
	OriginalReplayVersion   int
	DetailProjectionVersion int
	ReplayBefore            int64
	RestorationBefore       int64
	RestorationReviewAt     int64
}

func DiscoverLateBillingReportDays(ctx context.Context, today int64) error {
	db := usageReportMainDB(ctx).WithContext(ctx)
	logDB := usageReportLogDB(ctx).WithContext(ctx)
	var upper int64
	if err := logDB.Model(&Log{}).Select("id").Order("id DESC").Limit(1).Scan(&upper).Error; err != nil {
		return err
	}
	cursor := billingReportSourceCursor{ID: 1}
	err := db.Where("id = ?", 1).Take(&cursor).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	var previous int64
	if err == nil {
		previous = max(0, cursor.UpperLogID-1000)
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return db.Create(&billingReportSourceCursor{ID: 1, UpperLogID: upper}).Error
	}
	var logs []struct{ ID, CreatedAt int64 }
	if err := logDB.Model(&Log{}).Select("id, created_at").
		Where("id > ? AND id <= ? AND created_at < ? AND type IN ?", previous, upper, today, []int{LogTypeConsume, LogTypeRefund}).
		Order("id ASC").Limit(2000).Find(&logs).Error; err != nil {
		return err
	}
	byDay := make(map[int64][]int64)
	for _, row := range logs {
		at := time.Unix(row.CreatedAt, 0).In(UsageAnalyticsZone())
		day := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, at.Location()).Unix()
		byDay[day] = append(byDay[day], row.ID)
	}
	requestedAt := time.Now().UnixNano()
	dirtyDates := make([]int64, 0, len(byDay))
	for start, ids := range byDay {
		var head billingReportHead
		if err := db.Where("start = ?", start).Limit(1).Find(&head).Error; err != nil {
			return err
		}
		if head.Generation == "" {
			// Recent missing days already belong to the normal scheduler.
			if start >= today-dailyReportLookbackSeconds {
				continue
			}
		} else {
			var included int64
			if err := db.Model(&billingReportLine{}).Where("generation = ? AND source_id IN ?", head.Generation, ids).Count(&included).Error; err != nil {
				return err
			}
			if included == int64(len(ids)) {
				continue
			}
		}
		dirtyDates = append(dirtyDates, start)
	}
	if len(logs) == 2000 {
		upper = logs[len(logs)-1].ID
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := queueFullDailyReportRebuilds(tx, dirtyDates, requestedAt, false); err != nil {
			return err
		}
		return tx.Model(&cursor).Update("upper_log_id", max(cursor.UpperLogID, upper)).Error
	})
}
