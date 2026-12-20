package model

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func consumptionTestWorker(t *testing.T, mode string) (context.Context, *gorm.DB, consumptionWorker, int64) {
	t.Helper()
	var db *gorm.DB
	parallelDB := mode == "parallel" && os.Getenv("TEST_CONSUMPTION_CONCURRENCY_DSN") != ""
	if parallelDB {
		t.Setenv("TEST_BILLING_REPORT_DSN", os.Getenv("TEST_CONSUMPTION_CONCURRENCY_DSN"))
		db = consumptionFixture(t)
		tables, err := db.Migrator().GetTables()
		require.NoError(t, err)
		require.Empty(t, tables, "requires a disposable empty database")
	} else if mode == "storage" {
		db = consumptionFixture(t)
	} else {
		var err error
		db, err = gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
		require.NoError(t, err)
		sql, err := db.DB()
		require.NoError(t, err)
		sql.SetMaxOpenConns(1)
		t.Cleanup(func() { require.NoError(t, sql.Close()) })
	}
	prior := common.MainDatabaseType()
	if db.Dialector.Name() == "sqlite" {
		common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	}
	paused := statementPause.Swap(false)
	t.Cleanup(func() { common.SetMainDatabaseType(prior); statementPause.Store(paused) })
	day := time.Date(2026, 12, 31, 0, 0, 0, 0, billingStatementLocation).Unix()
	require.NoError(t, installConsumptionSchema(db, day, day+86400))
	for _, table := range []any{&SystemTaskLock{}, &BillingStatementMaintenance{}} {
		if !db.Migrator().HasTable(table) {
			require.NoError(t, db.Migrator().CreateTable(table))
		}
	}
	if mode == "storage" && os.Getenv("TEST_BILLING_REPORT_DSN") != "" {
		db = db.Begin()
		require.NoError(t, db.Error)
		t.Cleanup(func() { db.Rollback() })
	}
	require.NoError(t, db.Create(&BillingStatementMaintenance{ID: billingStatementMaintenanceRowID}).Error)
	for _, kind := range []string{UsageReportTaskType, BillingComparisonTaskType} {
		require.NoError(t, db.Create(&SystemTaskLock{Type: kind, TaskID: kind, LockedBy: "owner", LockedUntil: common.GetTimestamp() + 600}).Error)
	}
	ctx := context.WithValue(t.Context(), usageReportSourceKey{}, usageReportSource{main: db, logs: db})
	ctx = WithLowPriorityDailyReport(WithDailyReportWorkerBudget(ctx, func(c context.Context) error { return c.Err() }, func(c context.Context, n int) error { return c.Err() }, nil))
	ctx = WithDailyReportBatchExecutor(ctx, func(c context.Context, run func(context.Context) error) error { return run(c) })
	return ctx, db, consumptionWorker{UsageReportTaskType, "owner"}, day
}

func videoEvidence(day, id int64, user int, seconds *int64) consumptionFact {
	line := consumptionDetail{SourceID: id, FinishedAt: day + 1, Group: consumptionGroup{UserID: user, AppID: 3, ChannelID: 2}, Customer: customerMeters{Calls: 1, SecondsMicros: seconds}, FinalQuota: testQuota(80), OriginalQuota: testQuota(100)}
	if seconds == nil {
		line.Waiting = waitSettlement
		line.FinalQuota = nil
	}
	return consumptionFact{Key: []any{"task", id}, Line: line, Model: "video", Mode: "per_second", Unit: "second"}
}

func consumptionInputPage(rows ...consumptionFact) consumptionRead {
	return func(_ context.Context, h consumptionDay, _ int) (consumptionPage, error) {
		p := consumptionPage{Done: true}
		for _, in := range rows {
			if consumptionSourceMatches(h.Source, in.Key[0]) {
				p.Rows = append(p.Rows, in)
			}
		}
		return p, nil
	}
}

func TestConsumptionWorker(t *testing.T) {
	ctx, db, w, day := consumptionTestWorker(t, "storage")
	now := day + 86400 + dailyReportCloseDelay
	first := videoEvidence(day, 1, 8, nil)
	other := videoEvidence(day, 4, 7, common.GetPointer(int64(3)))
	read := consumptionInputPage(first, videoEvidence(day, 2, 8, common.GetPointer(int64(0))), videoEvidence(day, 3, 8, common.GetPointer(int64(5000000))), other)
	require.NoError(t, w.build(ctx, day, now, read))
	var d consumptionDaily
	require.NoError(t, publishedConsumption(db, day).Where("user_id = ?", 8).Take(&d).Error)
	assert.EqualValues(t, 3, d.Customer.Calls)
	assert.Equal(t, common.GetPointer(int64(5000000)), d.Customer.SecondsMicros)
	assert.EqualValues(t, 1, d.Pending)
	done := videoEvidence(day, 1, 8, common.GetPointer(int64(10000000)))
	for range 2 {
		require.NoError(t, w.complete(ctx, day, consumptionTasks, []consumptionFact{done}))
	}
	var after consumptionDaily
	require.NoError(t, db.Where("user_id=8").Take(&after).Error)
	assert.EqualValues(t, 3, after.Customer.Calls)
	assert.Equal(t, common.GetPointer(int64(15000000)), after.Customer.SecondsMicros)
	assert.EqualValues(t, 0, after.Pending)
	assert.Equal(t, testQuota(160), d.FinalQuota)
	assert.Equal(t, testQuota(240), after.FinalQuota)
	var revs []consumptionRevision
	require.NoError(t, db.Order("user_id").Find(&revs).Error)
	assert.Equal(t, []consumptionRevision{{day, 7, 1, 0}, {day, 8, 2, 0}}, revs)
	for range 2 {
		require.NoError(t, w.complete(ctx, day, consumptionTasks, []consumptionFact{videoEvidence(day, 1, 8, common.GetPointer(int64(12000000)))}))
	}
	var unchanged consumptionDaily
	require.NoError(t, db.Where("user_id=8").Take(&unchanged).Error)
	assert.Equal(t, after, unchanged)
	late := videoEvidence(day, 10, 9, common.GetPointer(int64(0)))
	require.NoError(t, w.complete(ctx, day, consumptionTasks, []consumptionFact{late}))
	var n int64
	require.NoError(t, db.Model(&consumptionDetail{}).Where("user_id=9").Count(&n).Error)
	assert.Zero(t, n)
}

func TestConsumptionCheckpoint(t *testing.T) {
	ctx, db, w, day := consumptionTestWorker(t, "sqlite")
	now := day + 86400 + dailyReportCloseDelay
	_, err := w.next(t.Context(), day, now)
	require.ErrorIs(t, err, ErrDailyReportDeferred)
	h, err := w.next(ctx, day-100*86400, now)
	require.NoError(t, err)
	assert.Equal(t, day, h.Day)
	empty := consumptionPage{Next: consumptionCursor{RowID: 7}}
	_, err = w.publishPage(ctx, h, empty, now-1)
	require.ErrorIs(t, err, ErrDailyReportDeferred)
	next, err := w.publishPage(ctx, h, empty, now)
	require.NoError(t, err)
	_, err = w.publishPage(ctx, h, empty, now)
	require.ErrorIs(t, err, ErrDailyReportDeferred)
	saved, err := w.next(ctx, day, now)
	require.NoError(t, err)
	assert.Equal(t, next, saved)
	head, err := w.publishPage(ctx, next, consumptionPage{Done: true}, now)
	require.NoError(t, err)
	page := consumptionPage{Next: consumptionCursor{RowID: 1}, Rows: []consumptionFact{videoEvidence(day, 1, 8, nil)}}
	require.NoError(t, db.Exec("CREATE TRIGGER stop_page BEFORE UPDATE ON consumption_days BEGIN SELECT RAISE(ABORT, 'stop'); END").Error)
	_, err = w.publishPage(ctx, head, page, now)
	require.ErrorContains(t, err, "stop")
	for _, table := range []any{&consumptionDetail{}, &consumptionDaily{}, &consumptionRevision{}, &consumptionIdentity{}} {
		var count int64
		require.NoError(t, db.Model(table).Count(&count).Error)
		assert.Zero(t, count)
	}
	require.NoError(t, db.Exec("DROP TRIGGER stop_page").Error)
	require.NoError(t, db.Model(&SystemTaskLock{}).Where("type = ?", UsageReportTaskType).Update("locked_by", "next").Error)
	_, err = w.publishPage(ctx, head, page, now)
	require.ErrorIs(t, err, ErrSystemTaskLockLost)
	w.runnerID = "next"
	_, err = w.publishPage(ctx, head, page, now)
	require.NoError(t, err)
	var count int64
	require.NoError(t, publishedConsumption(db, day).Model(&consumptionDetail{}).Count(&count).Error)
	assert.Zero(t, count)
	PauseBillingStatements()
	require.ErrorIs(t, w.build(ctx, day, now, consumptionInputPage()), ErrBillingStatementMaintenanceActive)
	statementPause.Store(false)
	gated := WithDailyReportWorkerBudget(ctx, func(context.Context) error { return nil }, func(context.Context, int) error { return ErrDailyReportResourcePressure }, nil)
	require.ErrorIs(t, w.build(gated, day, now, consumptionInputPage()), ErrDailyReportResourcePressure)
	failure := errors.New("source unavailable")
	require.ErrorIs(t, w.build(ctx, day, now, func(_ context.Context, h consumptionDay, _ int) (consumptionPage, error) {
		assert.EqualValues(t, 1, h.Cursor.RowID)
		return consumptionPage{}, failure
	}), failure)
	idle, err := w.next(ctx, day, now)
	require.NoError(t, err)
	assert.Zero(t, idle.Day)
	history, err := w.next(ctx, day-100*86400, now)
	require.NoError(t, err)
	assert.Equal(t, time.Unix(naturalMonthStartAt(day), 0).In(UsageAnalyticsZone()).AddDate(0, -1, 0).Unix(), history.Day)
	require.NoError(t, w.build(ctx, day, now+3600, consumptionInputPage()))
	require.NoError(t, publishedConsumption(db, day).Model(&consumptionDetail{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

func TestConsumptionConcurrentCompletion(t *testing.T) {
	ctx, db, w, day := consumptionTestWorker(t, "parallel")
	require.NoError(t, w.build(ctx, day, day+100000, consumptionInputPage(videoEvidence(day, 1, 8, nil))))
	if db.Dialector.Name() != "sqlite" {
		var ready sync.WaitGroup
		ready.Add(2)
		ctx = WithDailyReportBatchExecutor(ctx, func(c context.Context, run func(context.Context) error) error {
			return db.Connection(func(conn *gorm.DB) error {
				ready.Done()
				ready.Wait()
				return run(context.WithValue(c, usageReportSourceKey{}, usageReportSource{main: conn, logs: conn}))
			})
		})
	}
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			err := w.complete(ctx, day, consumptionTasks, []consumptionFact{videoEvidence(day, 1, 8, common.GetPointer(int64(10000000)))})
			assert.NoError(t, err)
		})
	}
	wg.Wait()
	var d consumptionDaily
	require.NoError(t, db.Take(&d).Error)
	assert.Equal(t, common.GetPointer(int64(10000000)), d.Customer.SecondsMicros)
	assert.EqualValues(t, 1, d.Customer.Calls)
	var rev consumptionRevision
	require.NoError(t, db.Where("user_id=8").Take(&rev).Error)
	assert.EqualValues(t, 2, rev.Revision)
}

func TestConsumptionReadOnlyGaps(t *testing.T) {
	ctx, db, w, day := consumptionTestWorker(t, "sqlite")
	gap := videoEvidence(day, 1, 8, nil)
	gap.Line.Waiting = 0
	waiting := videoEvidence(day, 2, 8, nil)
	require.NoError(t, w.build(ctx, day, day+100000, consumptionInputPage(gap, waiting)))
	items, err := w.pending(ctx, day, consumptionTasks, 0)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.EqualValues(t, 2, items[0].SourceID)
	// A simulated damaged derived row must not make the same business
	// identity eligible for initial admission a second time.
	require.NoError(t, db.Where("source_id = 2").Delete(&consumptionDetail{}).Error)
	require.NoError(t, w.complete(ctx, day, consumptionTasks, []consumptionFact{
		videoEvidence(day, 1, 8, common.GetPointer(int64(10))),
		videoEvidence(day, 2, 8, common.GetPointer(int64(20))),
	}))
	var d consumptionDaily
	require.NoError(t, db.Take(&d).Error)
	assert.EqualValues(t, 2, d.Customer.Calls)
	assert.Nil(t, d.Customer.SecondsMicros)
	var reasons []string
	require.NoError(t, db.Model(&consumptionException{}).Order("source_id").Pluck("reason", &reasons).Error)
	assert.Equal(t, []string{"ownership"}, reasons)
}

func TestConsumptionDayPriority(t *testing.T) {
	ctx, db, w, day := consumptionTestWorker(t, "sqlite")
	now := day + 2*86400 + dailyReportCloseDelay
	for _, want := range []int64{day + 86400, day} {
		h, err := w.next(ctx, day, now)
		require.NoError(t, err)
		require.Equal(t, want, h.Day)
		require.NoError(t, w.build(ctx, day, now, consumptionInputPage(videoEvidence(want, want, 8, common.GetPointer(int64(0))))))
	}
	h, err := w.next(ctx, day, now)
	require.NoError(t, err)
	assert.Zero(t, h.Day)
	var count int64
	require.NoError(t, db.Model(&consumptionDaily{}).Count(&count).Error)
	assert.EqualValues(t, 2, count)
}

func TestConsumptionOnlyTouchesPendingIdentity(t *testing.T) {
	ctx, db, w, day := consumptionTestWorker(t, "sqlite")
	first := videoEvidence(day, 1, 7, nil)
	second := videoEvidence(day, 2, 8, nil)
	third := videoEvidence(day, 3, 8, common.GetPointer(int64(5)))
	require.NoError(t, w.build(ctx, day, day+100000, consumptionInputPage(first, second, third)))
	require.NoError(t, db.Exec("CREATE TRIGGER unrelated BEFORE UPDATE ON consumption_daily WHEN OLD.user_id = 7 BEGIN SELECT RAISE(ABORT, 'unrelated group'); END").Error)
	var reads []int64
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("observe_detail_reads", func(tx *gorm.DB) {
		switch rows := tx.Statement.Dest.(type) {
		case *[]consumptionDetail:
			for _, line := range *rows {
				reads = append(reads, line.SourceID)
			}
		case *consumptionDetail:
			reads = append(reads, rows.SourceID)
		}
	}))
	require.NoError(t, w.complete(ctx, day, consumptionTasks, []consumptionFact{videoEvidence(day, 2, 8, common.GetPointer(int64(10)))}))
	assert.Equal(t, []int64{2}, reads)
	var d consumptionDaily
	require.NoError(t, db.Where("user_id=8").Take(&d).Error)
	assert.Equal(t, common.GetPointer(int64(15)), d.Customer.SecondsMicros)
}

func TestConsumptionPageWithRangeGapsPublishes(t *testing.T) {
	ctx, db, w, day := consumptionTestWorker(t, "sqlite")
	read := func(_ context.Context, h consumptionDay, _ int) (consumptionPage, error) {
		p := consumptionPage{Done: true}
		if h.Source == consumptionLogs {
			for id := int64(1); id <= 26; id++ {
				p.Exceptions = append(p.Exceptions, consumptionException{Day: h.Day, UserID: 7, Level: "range", Source: h.Source, SourceID: id, Reason: "evidence"})
			}
		}
		return p, nil
	}
	require.NoError(t, w.build(ctx, day, day+100000, read))
	var head consumptionDay
	require.NoError(t, db.Where("day = ?", day).Take(&head).Error)
	assert.Positive(t, head.PublishedAt)
	var n int64
	require.NoError(t, db.Model(&consumptionException{}).Count(&n).Error)
	assert.EqualValues(t, 26, n)
}

func TestConsumptionNextPrefersRecentMonths(t *testing.T) {
	ctx, db, w, day := consumptionTestWorker(t, "sqlite")
	now := day + 86400 + dailyReportCloseDelay
	require.NoError(t, db.Create(&consumptionDay{Day: day, Source: consumptionLogs, PublishedAt: now}).Error)
	old := day - 400*86400
	recent := time.Unix(naturalMonthStartAt(day), 0).In(UsageAnalyticsZone()).AddDate(0, -1, 0).Unix()
	h, err := w.next(ctx, old, now)
	require.NoError(t, err)
	assert.Equal(t, recent, h.Day)
	for d := recent; d < day; d += 86400 {
		require.NoError(t, db.Create(&consumptionDay{Day: d, Source: consumptionLogs, PublishedAt: now}).Error)
	}
	h, err = w.next(ctx, old, now)
	require.NoError(t, err)
	assert.Equal(t, old, h.Day)
}

// One scheduling unit. Each page releases the slot before pacing the write.
func (w consumptionWorker) build(ctx context.Context, first, now int64, read consumptionRead) error {
	head, err := w.next(ctx, first, now)
	if err != nil || head.Day == 0 {
		return err
	}
	return w.buildDay(ctx, head, now, time.Now(), read)
}
func (w consumptionWorker) complete(ctx context.Context, day int64, source int, rows []consumptionFact) error {
	return w.completePage(ctx, day, source, rows, nil)
}
func (w consumptionWorker) pending(ctx context.Context, day int64, source int, after int64) ([]consumptionOpen, error) {
	var items []consumptionOpen
	err := w.batch(ctx, 0, func(ctx context.Context) error {
		return publishedConsumption(usageReportMainDB(ctx).WithContext(ctx), day).
			Where("source = ? AND identity_id > ?", source, after).Order("identity_id").Limit(dailyReportWriteBatchSize(ctx, 500)).Find(&items).Error
	})
	return items, err
}

func TestConsumptionHistoryYieldsBeforeFirstRead(t *testing.T) {
	ctx, _, w, day := consumptionTestWorker(t, "sqlite")
	now := day + 3*86400 + dailyReportCloseDelay - 1
	err := w.buildDay(ctx, consumptionDay{Day: day}, now, time.Now().Add(-2*time.Second), func(context.Context, consumptionDay, int) (consumptionPage, error) {
		t.Fatal("old selection must yield when yesterday is due")
		return consumptionPage{}, nil
	})
	require.ErrorIs(t, err, ErrDailyReportDeferred)
}

func TestConsumptionAdaptivePageSize(t *testing.T) {
	for _, tc := range []struct{ rate, size int }{
		{25, 25}, {49, 25}, {50, 50}, {99, 50}, {100, 100}, {127, 100}, {128, 128}, {800, 128},
	} {
		assert.Equal(t, tc.size, adaptiveConsumptionPageSize(tc.rate), "rate %d", tc.rate)
	}
}

func TestConsumptionAdaptivePagesResume(t *testing.T) {
	ctx, db, w, s := consumptionDayFixture(t, "parallel")
	firstLimit, nextLimit := 128, 25
	if FastLocalConsumptionReports {
		firstLimit, nextLimit = 100, 100
	}
	var logs []Log
	wantIDs := []int64{1}
	for id := 1; id <= firstLimit+nextLimit+1; id++ {
		log, _ := consumptionTestLog(t, s.day, id, 10)
		if id > 1 && id <= nextLimit+1 {
			log.RequestId = "task-billing:" + log.RequestId
		} else if id > 1 {
			wantIDs = append(wantIDs, int64(id))
		}
		logs = append(logs, log)
	}
	require.NoError(t, db.Create(&logs).Error)

	rate := 800
	var grants, logLimits []int
	ctx = WithDailyReportWorkerBudget(ctx, func(c context.Context) error { return c.Err() }, func(_ context.Context, n int) error {
		grants = append(grants, n)
		if len(grants) == 2 {
			return ErrDailyReportResourcePressure
		}
		return nil
	}, func() int { return rate })
	read := func(c context.Context, h consumptionDay, limit int) (consumptionPage, error) {
		page, err := readConsumptionPage(c, h, limit)
		if h.Source == consumptionLogs {
			logLimits = append(logLimits, limit)
			rate = 25
		}
		return page, err
	}

	now := s.day + billingReportDaySeconds + dailyReportCloseDelay
	require.ErrorIs(t, w.build(ctx, s.day, now, read), ErrDailyReportResourcePressure)
	assert.Equal(t, []int{firstLimit, 1}, grants)
	var saved consumptionDay
	require.NoError(t, db.Take(&saved).Error)
	assert.EqualValues(t, nextLimit+2, saved.Cursor.RowID)
	assert.Zero(t, saved.PublishedAt)

	require.NoError(t, w.build(ctx, s.day, now, read))
	assert.Equal(t, []int{firstLimit, nextLimit, nextLimit, nextLimit}, logLimits)
	var ids []int64
	require.NoError(t, db.Model(&consumptionDetail{}).Order("source_id").Pluck("source_id", &ids).Error)
	assert.Equal(t, wantIDs, ids)
	var daily consumptionDaily
	require.NoError(t, publishedConsumption(db, s.day).Take(&daily).Error)
	assert.EqualValues(t, firstLimit+1, daily.Customer.Calls)
	assert.Equal(t, testQuota(int64(firstLimit+1)*10), daily.FinalQuota)
}

func TestConsumptionMixedPagePacing(t *testing.T) {
	ctx, _, w, day := consumptionTestWorker(t, "parallel")
	var grants []int
	ctx = WithDailyReportWorkerBudget(ctx, func(ctx context.Context) error { return ctx.Err() }, func(_ context.Context, n int) error { grants = append(grants, n); return nil }, nil)
	_, item := consumptionTestLog(t, day, 33, 80)
	page := consumptionPage{Rows: []consumptionFact{item}, Done: true}
	batchSize := dailyReportWriteBatchSize(ctx, 500)
	for i := 1; i <= batchSize; i++ {
		page.Exceptions = append(page.Exceptions, consumptionException{Day: day, Source: consumptionLogs, SourceID: int64(i), Level: "range", Reason: "evidence", UserID: 8})
	}
	_, err := w.publishPage(ctx, consumptionDay{Day: day, Source: consumptionLogs}, page, day+100000)
	require.NoError(t, err)
	assert.Equal(t, []int{batchSize, 1}, grants)

	page.writeGrant = 128
	page.Exceptions = make([]consumptionException, 128)
	_, err = w.publishPage(ctx, consumptionDay{Day: day, Source: consumptionLogs}, page, day+100000)
	require.ErrorIs(t, err, errConsumptionEvidence)
	assert.Equal(t, []int{batchSize, 1}, grants, "an oversized adaptive page is rejected before reserving writes")
}
