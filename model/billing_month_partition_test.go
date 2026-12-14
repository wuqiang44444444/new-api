package model

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPostgresBillingMonthCutover(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	if db.Dialector.Name() != "postgres" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := t.Context()
	require.NoError(t, db.AutoMigrate(&ArkPrefixCache{}, &ArkPrefixCacheHour{}, &BillingStatementRetention{}, &CustomerExportJob{}))
	require.NoError(t, db.Create(&Channel{Id: 21, Name: "fixture"}).Error)
	require.NoError(t, db.Create(&Log{UserId: 7, ChannelId: 21, TokenId: 4, Type: LogTypeConsume, Quota: 87, CreatedAt: start, ModelName: "fixture", RequestId: "before"}).Error)
	require.NoError(t, BuildBillingReportDay(ctx, start, "billing-test", "runner", nil, nil))
	before, err := CompareBillingReportDay(ctx, start, nil)
	require.NoError(t, err)
	expected, err := billingCustomerContent(ctx, db, before.Start, before.Previous, 7)
	require.NoError(t, err)
	require.NoError(t, db.Exec("ALTER TABLE billing_report_lines DROP COLUMN month_start").Error)
	require.NoError(t, db.Exec("ALTER TABLE billing_report_generations DROP COLUMN month_start").Error)
	reader := db.Begin()
	require.NoError(t, reader.Error)
	defer reader.Rollback()
	require.NoError(t, reader.Exec("LOCK TABLE billing_report_lines IN ACCESS SHARE MODE").Error)
	require.Error(t, prepareBillingRoutingColumns(db))
	require.NoError(t, reader.Rollback().Error)
	require.NoError(t, MigrateDailyReports(db))
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxIdleConns(1)
	progress := func(phase string, result any) { t.Log(phase, result) }
	require.NoError(t, MaintainBillingMonths(ctx, db, "apply", progress))
	require.NoError(t, MigrateDailyReports(db))
	require.NoError(t, MaintainBillingMonths(ctx, db, "verify", progress))
	storage, err := InspectMonthStorage(ctx, db)
	require.NoError(t, err)
	var active int64
	for _, m := range storage {
		require.Positive(t, m.OID)
		if m.CurrentRows > 0 {
			assert.Positive(t, m.TotalBytes)
			assert.Equal(t, m.TableBytes+m.IndexBytes, m.TotalBytes)
		}
		active += m.CurrentRows
	}
	assert.EqualValues(t, 1, active)
	next := time.Unix(naturalMonthStartAt(time.Now().Unix()), 0).In(UsageAnalyticsZone()).AddDate(0, 1, 0)
	// Remove an empty online leaf only in this disposable fixture.
	missing := "billing_lines_" + next.AddDate(0, -1, 0).Format("200601")
	require.NoError(t, db.Exec("DROP TABLE IF EXISTS "+missing).Error)
	require.ErrorIs(t, PrebuildBillingMonths(ctx, next, func() bool { return false }), ErrDailyReportResourcePressure)
	require.NoError(t, PrebuildBillingMonths(ctx, next, func() bool { return true }))
	require.True(t, db.Migrator().HasTable(missing))
	require.NoError(t, PrebuildBillingMonths(ctx, next, func() bool { return false }))
	after, err := CompareBillingReportDay(ctx, start, nil)
	require.NoError(t, err)
	require.Equal(t, before.Digest, after.Digest)
	assert.Equal(t, before.ByUser, after.ByUser)
	actual, err := billingCustomerContent(ctx, db, before.Start, before.Previous, 7)
	require.NoError(t, err)
	assert.Equal(t, expected, actual)
	at := time.Unix(start, 0).In(UsageAnalyticsZone())
	for _, row := range []billingReportLine{
		{Generation: before.Previous, SourceID: 1, MonthStart: start},
		{Generation: before.Previous, SourceID: 2, MonthStart: at.AddDate(0, 1, 0).Unix()},
		{Generation: before.Previous, SourceID: 2, MonthStart: at.AddDate(0, 24, 0).Unix()},
		{Generation: "unknown", SourceID: 2, MonthStart: start},
	} {
		require.Error(t, db.Create(&row).Error)
	}
	require.Error(t, db.Exec("UPDATE billing_report_generations SET start=start+86400 WHERE id=?", before.Previous).Error)
	for _, query := range []*gorm.DB{billingLinesForDay(db, start), billingLinesForGeneration(db, before.Previous)} {
		sql := db.ToSQL(func(tx *gorm.DB) *gorm.DB {
			return query.Session(&gorm.Session{DryRun: true}).Where("generation=?", before.Previous).Find(&[]billingReportLine{})
		})
		var plan []string
		require.NoError(t, db.Raw("EXPLAIN (ANALYZE, COSTS OFF) "+sql).Scan(&plan).Error)
		text := strings.Join(plan, "\n")
		t.Log(text)
		require.Contains(t, text, "billing_lines_"+at.Format("200601"))
		for _, line := range plan {
			if strings.Contains(line, "Scan") && strings.Contains(line, "billing_lines_") && !strings.Contains(line, "never executed") {
				assert.Contains(t, line, "billing_lines_"+at.Format("200601"))
			}
		}
	}
	require.NoError(t, db.Create(&Log{UserId: 7, ChannelId: 21, TokenId: 4, Type: LogTypeConsume, Quota: 11, CreatedAt: start + 1, ModelName: "fixture", RequestId: "late"}).Error)
	require.NoError(t, BuildBillingReportDay(ctx, start, "billing-test", "runner", nil, nil))
	changed, err := CompareBillingReportDay(ctx, start, nil)
	require.NoError(t, err)
	assert.EqualValues(t, 98, changed.ByUser[7].Gross)
	assert.False(t, changed.ByUser[7].disputed())
	require.NotEqual(t, before.Previous, changed.Previous)
	require.NoError(t, MaintainBillingMonths(ctx, db, "rollback", progress))
	require.NoError(t, MigrateDailyReports(db))
	restored, err := CompareBillingReportDay(ctx, start, nil)
	require.NoError(t, err)
	assert.Equal(t, changed.ByUser, restored.ByUser)
	assert.Equal(t, changed.Previous, restored.Previous)
	for i := 0; i < 10; i++ {
		more, err := PruneBillingReportGenerations(ctx, time.Now().Unix()+int64(i*120))
		require.NoError(t, err)
		if !more {
			break
		}
	}
	var old int64
	require.NoError(t, db.Model(&billingReportGeneration{}).Where("id=?", before.Previous).Count(&old).Error)
	require.Zero(t, old)
	require.NoError(t, MaintainBillingMonths(ctx, db, "apply", progress))
	require.NoError(t, MaintainBillingMonths(ctx, db, "verify", progress))
}

func TestPostgresBillingMonthFrozenExport(t *testing.T) {
	db, second, _ := setupBillingReportTest(t)
	if db.Dialector.Name() != "postgres" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := t.Context()
	first := second - billingReportDaySeconds
	require.NoError(t, db.AutoMigrate(&ArkPrefixCache{}, &ArkPrefixCacheHour{}, &BillingStatementRetention{}, &CustomerExportJob{}))
	require.NoError(t, db.Create(&Channel{Id: 21, Name: "fixture"}).Error)
	// IDs and event time are deliberately in opposite order across midnight.
	logs := []Log{
		{UserId: 7, TokenId: 4, ChannelId: 21, ModelName: "fixture", RequestId: "second", CreatedAt: second, Type: LogTypeConsume, Quota: 17},
		{UserId: 7, TokenId: 4, ChannelId: 21, ModelName: "fixture", RequestId: "first", CreatedAt: second - 1, Type: LogTypeConsume, Quota: 31},
		{UserId: 99, TokenId: 13, ChannelId: 21, ModelName: "fixture", RequestId: "other", CreatedAt: second + 1, Type: LogTypeConsume, Quota: 12},
	}
	require.NoError(t, db.Create(&logs).Error)
	for _, day := range []int64{first, second} {
		require.NoError(t, BuildBillingReportDay(ctx, day, "billing-test", "runner", nil, nil))
	}
	require.NoError(t, db.Exec("UPDATE billing_report_lines SET month_start=NULL WHERE source_id=?", logs[0].Id).Error)
	require.NoError(t, db.Exec("UPDATE billing_report_lines SET month_start=0 WHERE source_id=?", logs[1].Id).Error)
	end := second + billingReportDaySeconds - 1
	pinned, report, err := ResolveBillingReport(ctx, first, end, "")
	require.NoError(t, err)
	require.Equal(t, 2, report.PublishedDays)
	filters := CustomerExportFilters{StartTimestamp: first, EndTimestamp: end + 1}
	original, _, err := ReadBillingReportCustomerExportBatch(pinned, 7, filters, 0, 100)
	require.NoError(t, err)
	require.Len(t, original, 2)
	progress := func(phase string, result any) { t.Log(phase, result) }
	// A failed validation must leave the ordinary source readable, including
	// legacy unkeyed rows. No candidate becomes visible.
	require.NoError(t, db.Exec("UPDATE billing_report_lines SET month_start=? WHERE source_id=?", naturalMonthStartAt(first), logs[2].Id).Error)
	require.ErrorIs(t, MaintainBillingMonths(ctx, db, "apply", progress), ErrBillingMonthGate)
	assert.False(t, db.Migrator().HasTable("billing_report_lines_candidate"))
	require.NoError(t, db.Exec("UPDATE billing_report_lines SET month_start=? WHERE source_id=?", second, logs[2].Id).Error)
	require.NoError(t, MaintainBillingMonths(ctx, db, "apply", progress))
	require.NoError(t, MaintainBillingMonths(ctx, db, "verify", progress))
	require.NoError(t, MigrateDailyReports(db))
	migrated, _, err := ReadBillingReportCustomerExportBatch(pinned, 7, filters, 0, 100)
	require.NoError(t, err)
	require.Equal(t, original, migrated)
	ids, err := readStatementExportCandidateIDs(ctx, db, report.ids(), 7, 0, 1)
	require.NoError(t, err)
	require.Equal(t, []int64{int64(logs[0].Id)}, ids)
	rest, err := readStatementExportCandidateIDs(ctx, db, report.ids(), 7, ids[0], 10)
	require.NoError(t, err)
	require.Equal(t, []int64{int64(logs[1].Id)}, rest)
	other, err := readStatementExportCandidateIDs(ctx, db, report.ids(), 99, 0, 10)
	require.NoError(t, err)
	assert.Equal(t, []int64{int64(logs[2].Id)}, other)
}

func TestPostgresBillingMonthStartup(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	if db.Dialector.Name() != "postgres" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := t.Context()
	original := BillingStatementsPaused()
	t.Cleanup(func() { statementPause.Store(original) })
	require.NoError(t, db.AutoMigrate(&ArkPrefixCache{}, &ArkPrefixCacheHour{}, &BillingStatementRetention{}, &CustomerExportJob{}))
	require.NoError(t, db.Create(&Channel{Id: 21, Name: "fixture"}).Error)
	require.NoError(t, db.Create(&Log{UserId: 7, ChannelId: 21, TokenId: 4, Type: LogTypeConsume, Quota: 87, CreatedAt: start, ModelName: "fixture", RequestId: "before"}).Error)
	require.NoError(t, db.Exec(`INSERT INTO logs (user_id,channel_id,token_id,type,created_at,quota,model_name,request_id)
    SELECT 7,21,4,?,?::bigint+i,17,'fixture','next-'||i FROM generate_series(1,256) i`, LogTypeConsume, start).Error)
	require.NoError(t, BuildBillingReportDay(ctx, start, "billing-test", "runner", nil, nil))
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxIdleConns(1)
	noop := func(string, any) {}
	require.NoError(t, MaintainLogMonths(ctx, db, "apply", noop))
	PauseBillingStatements()
	require.NoError(t, migrateBillingStatementVersionDB())
	require.NoError(t, MigrateDailyReports(db))
	require.NoError(t, db.Create(&SystemTaskLock{Type: BillingComparisonTaskType, TaskID: "compare", LockedBy: "runner", LockedUntil: time.Now().Unix() + 60}).Error)
	require.ErrorIs(t, EnsureBillingMonths(ctx, "compare", "runner", noop), ErrDailyReportResourcePressure)
	_, err = recordStatementPause(ctx, db, time.Now().Unix())
	require.NoError(t, err)
	var firstPage int64
	limited := WithDailyReportBatchExecutor(ctx, func(batch context.Context, _ bool, run func(context.Context) error) error {
		if db.Migrator().HasTable("billing_copy_progress") {
			if err := db.Table("billing_copy_progress").Select("total").Scan(&firstPage).Error; err != nil {
				return err
			}
			if firstPage > 0 {
				return ErrDailyReportResourcePressure
			}
		}
		return run(batch)
	})
	require.ErrorIs(t, EnsureBillingMonths(limited, "compare", "runner", noop), ErrDailyReportResourcePressure)
	require.Positive(t, firstPage)
	require.Less(t, firstPage, int64(257))
	var originalStamp, resumed string
	stamp := "SELECT xmin::text FROM billing_report_lines_candidate ORDER BY source_id LIMIT 1"
	require.NoError(t, db.Raw(stamp).Scan(&originalStamp).Error)
	require.NotEmpty(t, originalStamp)
	require.NoError(t, MigrateDailyReports(db))
	err = EnsureBillingMonths(ctx, "compare", "runner", func(stage string, _ any) {
		if stage == "all_columns_equal" {
			require.NoError(t, db.Model(&SystemTaskLock{}).Where("task_id=?", "compare").Update("locked_by", "next").Error)
		}
	})
	require.ErrorIs(t, err, ErrSystemTaskLockLost)
	require.NoError(t, db.Raw(stamp).Scan(&resumed).Error)
	assert.Equal(t, originalStamp, resumed)
	m, err := inspectBillingMonths(db)
	require.NoError(t, err)
	assert.True(t, m.Ordinary)
	assert.True(t, m.Candidate)
	assert.False(t, m.Prior)
	// A concurrent change behind the saved cursor must invalidate it.
	require.NoError(t, db.Exec("UPDATE billing_report_lines SET request_id='corrected' WHERE request_id='before'").Error)
	writer := db.Begin()
	require.NoError(t, writer.Error)
	defer writer.Rollback()
	require.NoError(t, writer.Exec("UPDATE billing_report_lines SET request_id='newest' WHERE request_id='corrected'").Error)
	// Even an already dirty cursor must wait for a concurrent writer.
	require.Error(t, EnsureBillingMonths(ctx, "compare", "next", noop))
	require.NoError(t, writer.Commit().Error)
	require.NoError(t, MigrateDailyReports(db))
	require.NoError(t, EnsureBillingMonths(ctx, "compare", "next", noop))
	require.NoError(t, MigrateDailyReports(db))
	require.NoError(t, EnsureBillingMonths(ctx, "compare", "next", func(string, any) { t.Fatal("unexpected re-copy") }))
	require.NoError(t, MaintainBillingMonths(ctx, db, "verify", noop))
	var count int64
	require.NoError(t, db.Model(&billingReportLine{}).Where("month_start=?", start).Count(&count).Error)
	assert.EqualValues(t, 257, count)

	require.NoError(t, MaintainBillingMonths(ctx, db, "rollback", noop))
	require.NoError(t, MigrateDailyReports(db))
	require.NoError(t, EnsureBillingMonths(ctx, "compare", "next", func(string, any) { t.Fatal("rollback reversed") }))
	m, err = inspectBillingMonths(db)
	require.NoError(t, err)
	assert.True(t, m.Ordinary)
}
