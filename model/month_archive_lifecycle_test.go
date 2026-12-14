package model

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPostgresArchiveLifecycle(t *testing.T) {
	db, _, _ := setupBillingReportTest(t)
	if db.Dialector.Name() != "postgres" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := t.Context()
	require.NoError(t, migrateBillingStatementVersionDB())
	require.NoError(t, db.AutoMigrate(&ArkPrefixCache{}, &ArkPrefixCacheHour{}, &BillingStatementRetention{}, &CustomerExportJob{}))
	require.NoError(t, db.Create(&Channel{Id: 21, Name: "fixture"}).Error)
	jan := time.Date(time.Now().Year()-1, 1, 1, 0, 0, 0, 0, UsageAnalyticsZone())
	dec, second := jan.AddDate(0, -1, 0).Unix(), jan.Unix()
	first := second - 86400
	logs := []Log{
		{Id: 20, UserId: 7, TokenId: 4, ChannelId: 21, Type: LogTypeConsume, CreatedAt: second - 1, Quota: 90, RequestId: "old", ModelName: "fixture", Other: `{"contract_applicable":false,"statement_snapshot":{"snapshot_version":1,"billing_mode":"per_second","provider_model":"v","customer_model":"fixture","group_ratio":0.9},"group_ratio":0.9,"admin_info":{"statement_original_quota":100}}`},
		{Id: 40, UserId: 7, TokenId: 4, ChannelId: 21, Type: LogTypeConsume, CreatedAt: second, Quota: 35, RequestId: "new", ModelName: "fixture"},
		{Id: 41, UserId: 8, TokenId: 5, ChannelId: 21, Type: LogTypeConsume, CreatedAt: second, Quota: 650, RequestId: "other", ModelName: "fixture"},
	}
	require.NoError(t, db.Create(&logs).Error)
	for _, day := range []int64{first, second} {
		require.NoError(t, BuildBillingReportDay(ctx, day, "billing-test", "runner", nil, nil))
	}
	for day := dec; day < jan.AddDate(0, 1, 0).Unix(); day += 86400 {
		if day == first || day == second {
			continue
		}
		g := billingReportGeneration{ID: common.GetUUID(), Start: day, Published: true}
		require.NoError(t, db.Create(&g).Error)
		require.NoError(t, db.Create(&billingReportHead{Start: day, Generation: g.ID}).Error)
	}
	pinned, report, err := ResolveBillingReport(ctx, first, second+86399, "")
	require.NoError(t, err)
	require.Equal(t, 2, report.PublishedDays)
	filter := CustomerExportFilters{StartTimestamp: first, EndTimestamp: second + 86400}
	original, _, err := ReadBillingReportCustomerExportBatch(pinned, 7, filter, 0, 100)
	require.NoError(t, err)
	require.Len(t, original, 2)
	exportDays, err := report.CustomerStatementDetailExportDays(ctx, 7)
	require.NoError(t, err)
	require.Len(t, exportDays, 2)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxIdleConns(1)
	require.NoError(t, MaintainLogMonths(ctx, db, "apply", func(string, any) {}))
	require.NoError(t, MaintainBillingMonths(ctx, db, "apply", func(string, any) {}))
	path := filepath.Join(t.TempDir(), "history.sqlite")
	t.Setenv("MONTH_ARCHIVE_PATH", path)
	warm := func(path string) {
		var routes []monthArchiveRoute
		require.NoError(t, db.Where("state IN ?", []string{"detached", "released"}).Find(&routes).Error)
		for _, route := range routes {
			require.NoError(t, VerifyArchiveReceipts(ctx, path, []ArchiveReceipt{route.ArchiveReceipt}))
		}
	}
	require.NoError(t, db.AutoMigrate(&monthArchiveRoute{}, &SystemInstance{}))
	t.Run("ordinary log reads need no archive slots", func(t *testing.T) {
		for i := 0; i < cap(archiveReaders); i++ {
			archiveReaders <- struct{}{}
			defer func() { <-archiveReaders }()
		}
		src, closeRead, err := archiveReadDB(ctx, db, "logs", 0, 0, 0, nil)
		require.NoError(t, err)
		defer closeRead()
		var count int64
		require.NoError(t, src.Model(&Log{}).Count(&count).Error)
		assert.EqualValues(t, len(logs), count)
	})
	t.Run("single connection export releases channel lookup before cursor", func(t *testing.T) {
		pool, err := db.DB()
		require.NoError(t, err)
		previous := pool.Stats().MaxOpenConnections
		pool.SetMaxOpenConns(1)
		defer pool.SetMaxOpenConns(previous)
		read, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		exported := 0
		require.NoError(t, StreamAllLogs(read, LogFilter{}, common.RoleRootUser, func(l *Log) error {
			assert.Equal(t, "fixture", l.ChannelName)
			exported++
			return nil
		}))
		assert.Equal(t, len(logs), exported)
	})
	paused := WithDailyReportBatchExecutor(ctx, func(context.Context, bool, func(context.Context) error) error { return ErrDailyReportResourcePressure })
	require.ErrorIs(t, advanceArchiveMonth(paused, db, path, dec, "logs", true), ErrDailyReportResourcePressure)
	reader := db.Begin()
	defer reader.Rollback()
	require.NoError(t, reader.Exec("LOCK TABLE ONLY logs IN ACCESS SHARE MODE").Error)
	require.Error(t, advanceArchiveMonth(ctx, db, path, dec, "logs", true))
	require.NoError(t, reader.Rollback().Error)
	// A deferred archive must not block next month's prebuild. A missing
	// guard, however, invalidates both the prebuild and the cutover.
	_, leaf, err := archivePartition("logs", dec)
	require.NoError(t, err)
	_, err = InspectLogMonthCoverage(ctx, db, time.Now())
	require.NoError(t, err)
	require.NoError(t, db.Exec("ALTER TABLE "+leaf+" DISABLE TRIGGER archive_change").Error)
	_, err = InspectLogMonthCoverage(ctx, db, time.Now())
	require.ErrorIs(t, err, errLogPartitionUnsafe)
	require.ErrorIs(t, advanceArchiveMonth(ctx, db, path, dec, "logs", true), errArchiveIntegrity)
	require.NoError(t, db.Exec("ALTER TABLE "+leaf+" ENABLE TRIGGER archive_change").Error)
	// An actual concurrent modification forces the unpublished copy to
	// be discarded and re-read, even when the financial result is unchanged.
	require.NoError(t, db.Model(&Log{}).Where("id=? AND created_at=?", 20, second-1).UpdateColumn("quota", 90).Error)
	f := LogFilter{StartTimestamp: first, EndTimestamp: second + 100, TokenID: 4}
	for _, at := range []int64{dec, second} {
		for _, ds := range []string{"logs", "billing"} {
			require.NoError(t, advanceArchiveMonth(ctx, db, path, at, ds, true), ds)
		}
		warm(path)
		totals, err := GetLogRangeStatistics(ctx, 7, f, 0, true)
		require.NoError(t, err)
		assert.EqualValues(t, 2, totals.Total)
		assert.EqualValues(t, 125, totals.Quota)
		exported, _, err := ReadBillingReportCustomerExportBatch(pinned, 7, filter, 0, 100)
		require.NoError(t, err)
		require.Equal(t, original, exported)
		days, err := report.CustomerStatementDetailExportDays(ctx, 7)
		require.NoError(t, err)
		require.Equal(t, exportDays, days)
		other, err := report.CustomerStatementDetailExportDays(ctx, 8)
		require.NoError(t, err)
		require.Len(t, other, 1)
		require.Equal(t, second, other[0].StartTimestamp)
	}
	require.NoError(t, db.Exec("INSERT INTO logs (id,user_id,token_id,type,created_at,quota,request_id) OVERRIDING SYSTEM VALUE VALUES (10,7,4,?,?,12,'late')", LogTypeConsume, second-2).Error)
	page, err := GetNumberedUsageLogPage(ctx, 7, f, "start", 1, 2, 0, common.RoleCommonUser)
	require.NoError(t, err)
	require.Len(t, page.Items, 2)
	require.EqualValues(t, 3, page.Total)
	next, err := GetNumberedUsageLogPage(ctx, 7, f, page.PageSnapshot, 2, 2, 0, common.RoleCommonUser)
	require.NoError(t, err)
	require.Len(t, next.Items, 1)
	assert.Equal(t, 12, next.Items[0].Quota)
	detail, err := GetLogCursorDetail(ctx, 7, page.DetailRefs[0])
	require.NoError(t, err)
	assert.Equal(t, 35, detail.Quota)
	_, err = GetLogCursorDetail(ctx, 8, page.DetailRefs[0])
	require.Error(t, err)
	var checked monthArchiveRoute
	require.NoError(t, db.Where("month=? AND dataset=?", dec, "logs").Take(&checked).Error)
	archiveChecks.Delete(path + "|" + checked.Digest)
	_, err = GetLogRangeStatistics(ctx, 7, f, 0, true)
	require.ErrorIs(t, err, ErrDailyReportResourcePressure)
	assert.False(t, archiveReceiptReady(path, checked.ArchiveReceipt))
	warm(path)
	backup := path + ".recovery"
	require.NoError(t, BackupMonthArchive(ctx, path, backup))
	require.NoError(t, os.Rename(path, path+".lost"))
	_, err = GetLogRangeStatistics(ctx, 7, f, 0, true)
	require.Error(t, err)
	require.Error(t, advanceArchiveMonth(ctx, db, path, dec, "logs", true))
	require.Error(t, advanceArchiveMonth(ctx, db, path, jan.AddDate(0, 1, 0).Unix(), "billing", true))
	require.NoFileExists(t, path)
	require.NoError(t, db.Create(&Log{CreatedAt: time.Now().Unix(), UserId: 7, Type: LogTypeConsume, Quota: 9}).Error)
	// A missing file must not block delivery, revive old usage correction,
	// or make a repeated acknowledgement increment the cumulative amount.
	require.NoError(t, db.AutoMigrate(&AuditLog{}, &QuotaData{}))
	require.NoError(t, db.Model(&User{}).Where("id=7").Updates(map[string]any{"used_quota": 125, "quota": 500, "created_at": first}).Error)
	require.NoError(t, db.Create(&User{Id: 11, Username: "new-account", AffCode: "new123", CreatedAt: time.Now().Unix() + 1}).Error)
	task := Task{TaskID: "offline-delivery", UserId: 7, ChannelId: 21}
	require.NoError(t, db.Create(&task).Error)
	protected := jan.AddDate(0, 1, 0).Unix()
	event := TaskBillingDelivery{TaskRowID: task.ID, Event: "create", AfterQuota: 9, CreatedAt: protected}
	require.NoError(t, db.Create(&event).Error)
	request := fmt.Sprintf("task-billing:%d:create", task.ID)
	// Log persisted but delivery was not yet acknowledged.
	require.NoError(t, db.Create(&Log{UserId: 7, ChannelId: 21, Type: LogTypeConsume, Quota: 9, CreatedAt: protected, RequestId: request}).Error)
	for range 2 {
		require.NoError(t, DeliverTaskBillingLog(ctx, event.ID, func(task *Task, d TaskBillingDelivery) (*Log, error) {
			return &Log{Type: LogTypeConsume, Quota: d.AfterQuota, UserId: task.UserId, ChannelId: task.ChannelId}, nil
		}))
		repair, err := RepairRecordedUserUsage(db, db)
		require.NoError(t, err)
		require.Zero(t, repair.Corrected)
		require.Contains(t, repair.Blocked, 7)
		require.NotContains(t, repair.Blocked, 11)
		var user User
		require.NoError(t, db.First(&user, 7).Error)
		require.EqualValues(t, 134, user.UsedQuota)
		require.EqualValues(t, 500, user.Quota)
	}
	var count int64
	require.NoError(t, db.Model(&Log{}).Where("request_id=?", request).Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.NoError(t, db.First(&event, event.ID).Error)
	require.Positive(t, event.DeliveredAt)
	_, err = CollectUserUsageRepairEvidence(db, db, 7)
	require.ErrorIs(t, err, errUsageRepairArchived)
	require.NoFileExists(t, path)
	require.NoError(t, RestoreMonthArchive(ctx, db, backup, path))
	require.NoError(t, db.Exec("ALTER TABLE month_archive_routes RENAME COLUMN source_oid TO source_o_id").Error)
	require.NoError(t, db.Migrator().DropColumn(&monthArchiveRoute{}, "DetachedAt"))
	require.NoError(t, db.Migrator().DropColumn(&monthArchiveRoute{}, "RetryAfter"))
	_, err = CollectUserUsageRepairEvidence(db, db, 7)
	require.ErrorIs(t, err, errUsageRepairArchived)
	require.NoError(t, db.Create(&SystemTaskLock{Type: MonthArchiveTaskType, TaskID: "archive", LockedBy: "runner", LockedUntil: time.Now().Unix() + 60}).Error)
	require.ErrorIs(t, MaintainMonthArchives(ctx, path, "archive", "stale"), ErrSystemTaskLockLost)
	for _, at := range []int64{dec, second} {
		require.NoError(t, MaintainMonthArchives(ctx, path, "archive", "runner"))
		for _, ds := range []string{"logs", "billing"} {
			_, leaf, err := archivePartition(ds, at)
			require.NoError(t, err)
			require.False(t, db.Migrator().HasTable(leaf+"_sealed"))
		}
	}
	warm(path)
	totals, err := GetLogRangeStatistics(ctx, 7, f, 0, true)
	require.NoError(t, err)
	assert.EqualValues(t, 137, totals.Quota)
	exported, _, err := ReadBillingReportCustomerExportBatch(pinned, 7, filter, 0, 100)
	require.NoError(t, err)
	require.Equal(t, original, exported)

	days, err := report.CustomerStatementDetailExportDays(ctx, 7)
	require.NoError(t, err)
	require.Equal(t, exportDays, days)
	// Upgrade a legacy whole-file backup before a new seal. A paused
	// copy must not consume the late event or expose a partial receipt.
	basePart, err := archivePartPath(path+".parts", checked.ArchiveReceipt)
	require.NoError(t, err)
	require.NoError(t, os.Remove(basePart))
	require.ErrorIs(t, advanceArchiveMonth(paused, db, path, dec, "logs.1", true), ErrDailyReportResourcePressure)
	require.NoFileExists(t, basePart)
	require.NoError(t, db.Model(&Log{}).Where("created_at=? AND id=?", second-2, 10).Count(&count).Error)
	require.EqualValues(t, 1, count)
	// A late low ID on the replacement leaf is independently sealed. The
	// original backup cannot be accepted as a recovery of this new round.
	require.NoError(t, nextArchiveMonth(ctx, db, path, "logs"))
	require.FileExists(t, basePart)
	var late monthArchiveRoute
	require.NoError(t, db.Where("month=? AND dataset=?", dec, "logs.1").Take(&late).Error)
	require.Equal(t, "detached", late.State)
	require.EqualValues(t, 1, late.Events)
	require.EqualValues(t, 12, late.Debits)
	require.ErrorIs(t, RestoreMonthArchive(ctx, db, backup, path+".stale"), errArchiveIntegrity)
	require.NoFileExists(t, path+".stale")
	require.NoError(t, nextArchiveMonth(ctx, db, path, "logs"))
	require.NoError(t, db.Where("month=? AND dataset=?", dec, "logs.1").Take(&late).Error)
	require.Equal(t, "released", late.State)
	recovered := path + ".second"
	part, err := archivePartPath(path+".parts", late.ArchiveReceipt)
	require.NoError(t, err)
	standalone, closePart, err := openMonthArchive(part, false)
	require.NoError(t, err)
	var copies int64
	require.NoError(t, standalone.Model(&ArchiveReceipt{}).Count(&copies).Error)
	assert.EqualValues(t, 1, copies)
	require.NoError(t, standalone.Model(&archiveEntry{}).Count(&copies).Error)
	assert.Equal(t, late.Entries, copies)
	closePart()
	require.NoError(t, os.Rename(part, part+".missing"))
	inventory, err := InspectArchiveInventory(ctx, db, path)
	require.NoError(t, err)
	assert.Equal(t, 1, inventory.MissingParts)
	assert.Positive(t, inventory.Released)
	assert.Positive(t, inventory.PartBytes)
	assert.Positive(t, inventory.QueryBytes)
	require.Error(t, RestoreMonthArchive(ctx, db, path+".parts", recovered))
	require.NoFileExists(t, recovered)
	require.NoError(t, os.Rename(part+".missing", part))
	require.NoError(t, RestoreMonthArchive(ctx, db, path+".parts", recovered))
	reassembled, closeReassembled, err := openMonthArchive(recovered, false)
	require.NoError(t, err)
	require.True(t, reassembled.Migrator().HasIndex(&archiveEntry{}, "archive_event_source"))
	closeReassembled()
	warm(recovered)
	warm(path)
	t.Setenv("MONTH_ARCHIVE_PATH", recovered)
	totals, err = GetLogRangeStatistics(ctx, 7, f, 0, true)
	require.NoError(t, err)
	assert.EqualValues(t, 3, totals.Total)
	assert.EqualValues(t, 137, totals.Quota)
	t.Setenv("MONTH_ARCHIVE_PATH", path)
	// A new refund references an archived preauthorization. Its second
	// occurrence must invalidate uniqueness even across the year boundary.
	refund := Log{UserId: 7, TokenId: 4, ChannelId: 21, Type: LogTypeRefund, Quota: 90, ModelName: "fixture", RequestId: "refund", CreatedAt: time.Now().AddDate(0, 0, -3).In(UsageAnalyticsZone()).Unix(), Other: `{"admin_info":{"original_preauth_log_id":20}}`}
	require.NoError(t, db.Create(&refund).Error)
	day := time.Unix(refund.CreatedAt, 0).In(UsageAnalyticsZone())
	at := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, day.Location()).Unix()
	require.NoError(t, BuildBillingReportDay(ctx, at, "billing-test", "runner", nil, nil))
	c, err := CompareBillingReportDay(ctx, at, nil)
	require.NoError(t, err)
	require.EqualValues(t, 90, c.ByUser[7].Returned)
	require.Zero(t, c.ByUser[7].UnreadableReference)
	refund.Id = 0
	refund.RequestId = "refund-duplicate"
	require.NoError(t, db.Create(&refund).Error)
	counts, err := scanBillingStatementRefundReferences(ctx, 7, 4, []int64{20}, 0)
	require.NoError(t, err)
	require.Equal(t, 2, counts[20])
	require.NoError(t, db.Exec("INSERT INTO logs (id,user_id,token_id,type,created_at,quota,request_id) OVERRIDING SYSTEM VALUE VALUES (20,7,4,?,?,91,'conflict')", LogTypeConsume, second-1).Error)
	_, err = GetLogRangeStatistics(ctx, 7, f, 0, true)
	require.ErrorIs(t, err, errArchiveIntegrity)
	// A duplicate ID cannot be sealed in a subsequent round.
	require.ErrorIs(t, nextArchiveMonth(ctx, db, path, "logs"), errArchiveIntegrity)
	require.NoError(t, db.Model(&Log{}).Where("request_id=?", "conflict").Count(&count).Error)
	require.EqualValues(t, 1, count)
	// A later base month cannot reintroduce a supplement identity.
	duplicateMonth := jan.AddDate(0, 4, 0).Unix()
	require.NoError(t, db.Exec("INSERT INTO logs (id,user_id,token_id,type,created_at,quota,request_id) OVERRIDING SYSTEM VALUE VALUES (10,7,4,?,?,12,'other-month')", LogTypeConsume, duplicateMonth).Error)
	require.ErrorIs(t, attemptArchiveMonth(ctx, db, path, duplicateMonth, "logs"), errArchiveIntegrity)
	// An unacknowledged event holds only its own month.
	delivered := event.DeliveredAt
	require.NoError(t, db.Model(&event).UpdateColumn("delivered_at", 0).Error)
	good := jan.AddDate(0, 2, 0).Unix()
	require.NoError(t, db.Create(&Log{UserId: 7, Type: LogTypeConsume, Quota: 7, CreatedAt: good}).Error)
	require.ErrorIs(t, nextArchiveMonth(ctx, db, path, "logs"), errArchiveIntegrity)
	var held monthArchiveRoute
	require.NoError(t, db.Where("dataset=? AND month=?", "logs", protected).Take(&held).Error)
	require.Equal(t, "copying", held.State)
	require.Greater(t, held.RetryAfter, time.Now().Unix())
	require.NoError(t, db.Model(&Log{}).Where("request_id=?", request).Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.NoError(t, nextArchiveMonth(ctx, db, path, "logs"))
	var route monthArchiveRoute
	require.NoError(t, db.Where("dataset=? AND month=?", "logs", good).Take(&route).Error)
	require.Equal(t, "detached", route.State)
	require.EqualValues(t, 7, route.Debits)
	require.NoError(t, db.Model(&event).UpdateColumn("delivered_at", delivered).Error)
	require.NoError(t, advanceArchiveMonth(ctx, db, path, protected, "logs", true))
	require.NoError(t, db.Model(&event).UpdateColumn("after_quota", 17).Error)
	require.ErrorIs(t, advanceArchiveMonth(ctx, db, path, protected, "logs", true), errArchiveIntegrity)
	_, protectedLeaf, err := archivePartition("logs", protected)
	require.NoError(t, err)
	require.True(t, db.Migrator().HasTable(protectedLeaf+"_sealed"))
	require.NoError(t, db.Model(&event).UpdateColumn("after_quota", 9).Error)
	require.NoError(t, db.Where("dataset=? AND month=?", "logs", protected).Take(&held).Error)
	refundEvent := TaskBillingDelivery{TaskRowID: task.ID, Event: "refund", BeforeQuota: 9, CreatedAt: protected + 120, DeliveredAt: held.DetachedAt}
	require.NoError(t, db.Create(&refundEvent).Error)
	refundLog := Log{UserId: 7, ChannelId: 21, Type: LogTypeRefund, Quota: 11, CreatedAt: refundEvent.CreatedAt, RequestId: fmt.Sprintf("task-billing:%d:refund", task.ID)}
	require.NoError(t, db.Create(&refundLog).Error)
	require.ErrorIs(t, advanceArchiveMonth(ctx, db, path, protected, "logs", true), errArchiveIntegrity)
	require.NoError(t, db.Model(&Log{}).Where("id=? AND created_at=?", refundLog.Id, refundLog.CreatedAt).UpdateColumn("quota", 9).Error)
	require.NoError(t, advanceArchiveMonth(ctx, db, path, protected, "logs", true))
	require.False(t, db.Migrator().HasTable(protectedLeaf+"_sealed"))
	for range 2 {
		require.NoError(t, advanceArchiveMonth(ctx, db, path, protected, "logs.1", true))
	}
	require.NoError(t, DeliverTaskBillingLog(ctx, event.ID, func(*Task, TaskBillingDelivery) (*Log, error) { return nil, assert.AnError }))
	require.NoError(t, db.Model(&Log{}).Where("request_id=?", request).Count(&count).Error)
	require.Zero(t, count)
	warm(path)
	taskTotals, err := GetLogRangeStatistics(ctx, 7, LogFilter{StartTimestamp: protected, EndTimestamp: protected + 60}, 0, true)
	require.NoError(t, err)
	assert.EqualValues(t, 9, taskTotals.Quota)
	require.NoError(t, db.Create(&Log{UserId: 7, ChannelId: 21, Type: LogTypeConsume, Quota: 9, CreatedAt: protected, RequestId: request}).Error)
	_, err = GetLogRangeStatistics(ctx, 7, LogFilter{StartTimestamp: protected, EndTimestamp: protected + 60}, 0, true)
	require.ErrorIs(t, err, errArchiveIntegrity)
	require.ErrorIs(t, advanceArchiveMonth(ctx, db, path, protected, "logs.2", true), errArchiveIntegrity)
	bad := jan.AddDate(0, 3, 0).Unix()
	require.NoError(t, db.Exec("INSERT INTO logs (id,user_id,token_id,type,created_at,quota,request_id) OVERRIDING SYSTEM VALUE VALUES (-1,7,4,?,?,1,'invalid'),(88,7,4,?,?,1,'valid')", LogTypeConsume, bad, LogTypeConsume, bad+1).Error)
	require.ErrorIs(t, advanceArchiveMonth(ctx, db, path, bad, "logs", true), errArchiveIntegrity)
	var retained int64
	require.NoError(t, db.Model(&Log{}).Where("created_at BETWEEN ? AND ?", bad, bad+1).Count(&retained).Error)
	require.EqualValues(t, 2, retained)
}
