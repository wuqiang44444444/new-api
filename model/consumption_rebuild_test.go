package model

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConsumptionRebuildDay(t *testing.T) {
	ctx, db, w, s := consumptionDayFixture(t, "parallel")
	require.NoError(t, db.Migrator().CreateTable(&User{}, &UpstreamUsageReceipt{}, &UpstreamUsageBinding{}))
	require.NoError(t, db.Create(&[]User{{Id: 7, AffCode: "owner", Username: "owner", Status: common.UserStatusEnabled, Role: common.RoleCommonUser}, {Id: 8, AffCode: "admin", Username: "admin", Status: common.UserStatusEnabled, Role: common.RoleAdminUser}, {Id: 9, AffCode: "root", Username: "root", Status: common.UserStatusEnabled, Role: common.RoleRootUser}}).Error)
	now := s.day + 86400 + dailyReportCloseDelay
	log, _ := consumptionTestLog(t, s.day, 1, 80)
	require.NoError(t, db.Create(&log).Error)
	require.NoError(t, w.build(ctx, s.day, now, readConsumptionPage))
	reader := NewConsumptionReader(db, s.day)
	filter := ConsumptionFilter{View: "self", Group: "total", Start: s.day, End: s.day + 86400}
	orig, err := reader.Select(ctx, 7, filter, now)
	require.NoError(t, err)
	require.Len(t, orig.Pins, 1)
	for _, actor := range []int{7, 8, 10} {
		_, err = queueConsumptionRebuild(db, actor, s.day)
		require.ErrorIs(t, err, ErrConsumptionScope)
	}
	_, err = queueConsumptionRebuild(db, 9, s.day-86400)
	require.ErrorIs(t, err, ErrConsumptionChanged)
	// Simulate an incorrect derived amount and a new, out-of-window log.
	require.NoError(t, db.Model(&consumptionDetail{}).Where("day=?", s.day).Update("final_quota", 3).Error)
	late, _ := consumptionTestLog(t, s.day, 2, 130)
	require.NoError(t, db.Create(&late).Error)
	require.NoError(t, db.Model(&BillingStatementMaintenance{}).Where("id=?", billingStatementMaintenanceRowID).Update("enabled", true).Error)
	_, err = queueConsumptionRebuild(db, 9, s.day)
	require.ErrorIs(t, err, ErrBillingStatementMaintenanceActive)
	require.NoError(t, reader.Validate(ctx, 7, orig, false))
	require.NoError(t, db.Model(&BillingStatementMaintenance{}).Where("id=?", billingStatementMaintenanceRowID).Update("enabled", false).Error)
	var wg sync.WaitGroup
	var results [2]ConsumptionRebuildStatus
	var errs [2]error
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = queueConsumptionRebuild(db, 9, s.day)
		}()
	}
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	job := results[0]
	assert.Equal(t, "queued", job.RebuildStatus)
	assert.Equal(t, job, results[1])
	pending, err := reader.Select(ctx, 7, filter, now)
	require.NoError(t, err)
	assert.Empty(t, pending.Pins)
	assert.Equal(t, "building", pending.Calendar[0].Status)
	require.NoError(t, reader.RebuildStatuses(ctx, pending.Calendar))
	assert.Equal(t, job, pending.Calendar[0].ConsumptionRebuildStatus)
	require.ErrorIs(t, reader.Validate(ctx, 7, orig, false), ErrConsumptionChanged)
	require.ErrorIs(t, w.complete(ctx, s.day, consumptionTasks, nil), ErrDailyReportDeferred)
	require.NoError(t, db.Create(&consumptionProgress{ID: 1, FirstDay: s.day, NextDay: s.day + 86400}).Error)
	run := func() error { return RunConsumptionPass(ctx, w.taskID, w.runnerID, now, time.Minute) }
	require.NoError(t, run())
	var result consumptionRebuild
	require.NoError(t, db.First(&result, job.RebuildID).Error)
	require.Equal(t, "published", result.Status, result.Failure)
	assert.Nil(t, result.ActiveDay)
	assert.Equal(t, 9, result.Actor)
	var detail consumptionDetail
	require.NoError(t, db.Where("day=?", s.day).Take(&detail).Error)
	assert.Equal(t, testQuota(80), detail.FinalQuota)
	var daily consumptionDaily
	require.NoError(t, db.Where("day=?", s.day).Take(&daily).Error)
	assert.EqualValues(t, 1, daily.CustomerRows)
	assert.Equal(t, testQuota(80), daily.FinalQuota)
	assert.Nil(t, detail.OriginalQuota)
	assert.Equal(t, testQuota(80), daily.OriginalQuota)
	assert.Zero(t, daily.MissingOriginal)
	require.ErrorIs(t, reader.Validate(ctx, 7, orig, false), ErrConsumptionChanged)
	var head consumptionDay
	require.NoError(t, db.Where("day=?", s.day).Take(&head).Error)
	assert.Equal(t, consumptionTasks, head.Source)
	assert.Greater(t, head.PublishedAt, now)
	// A missing source fails closed. Retry starts clean, retaining source identity.
	require.NoError(t, db.Migrator().RenameTable("logs", "saved_test_logs"))
	failed, err := queueConsumptionRebuild(db, 9, s.day)
	require.NoError(t, err)
	require.NoError(t, run())
	var attempt consumptionRebuild
	require.NoError(t, db.First(&attempt, failed.RebuildID).Error)
	require.Equal(t, "failed", attempt.Status)
	require.NoError(t, run())
	hidden, err := reader.Select(ctx, 7, filter, now)
	require.NoError(t, err)
	assert.Empty(t, hidden.Pins)
	assert.True(t, hidden.Calendar[0].Failed)
	require.NoError(t, db.Migrator().RenameTable("saved_test_logs", "logs"))
	retry, err := queueConsumptionRebuild(db, 9, s.day)
	require.NoError(t, err)
	assert.NotEqual(t, failed.RebuildID, retry.RebuildID)
	require.NoError(t, run())
	done, err := reader.Select(ctx, 7, filter, now)
	require.NoError(t, err)
	require.Len(t, done.Pins, 1)
	var n int64
	require.NoError(t, db.Model(&Log{}).Count(&n).Error)
	assert.EqualValues(t, 2, n)
	partitioned, e := consumptionPartitioned(db)
	require.NoError(t, e)
	if partitioned {
		require.NoError(t, db.Exec("ALTER TABLE consumption_details DETACH PARTITION consumption_details_202612").Error)
		_, err = queueConsumptionRebuild(db, 9, s.day)
		require.NoError(t, err)
		require.NoError(t, run())
		var broken consumptionRebuild
		require.NoError(t, db.Last(&broken).Error)
		assert.Equal(t, "failed", broken.Status)
	}
}

func TestConsumptionRebuildResume(t *testing.T) {
	ctx, db, w, s := consumptionDayFixture(t, "parallel")
	require.NoError(t, db.Migrator().CreateTable(&User{}, &UpstreamUsageReceipt{}, &UpstreamUsageBinding{}))
	require.NoError(t, db.Create(&User{Id: 9, Username: "root", Status: common.UserStatusEnabled, Role: common.RoleRootUser}).Error)
	batchSize := 25
	if FastLocalConsumptionReports {
		batchSize = 100
	}
	logCount := batchSize + 1
	for i := 1; i <= logCount; i++ {
		log, _ := consumptionTestLog(t, s.day, i, 10)
		require.NoError(t, db.Create(&log).Error)
	}
	task := Task{ID: int64(logCount + 1), UserId: 7, AppID: 5, ChannelId: 2, TaskID: "pending", Status: TaskStatusSuccess, FinishTime: s.day + 60, Quota: 28, BillingState: TaskBillingStateDebt, PrivateData: TaskPrivateData{BillingContext: &TaskBillingContext{PerCallBilling: true}}}
	require.NoError(t, db.Create(&task).Error)
	require.NoError(t, w.build(ctx, s.day, s.day+100000, readConsumptionPage))
	var opens []consumptionOpen
	require.NoError(t, db.Find(&opens).Error)
	require.Len(t, opens, 1)
	_, err := queueConsumptionRebuild(db, 9, s.day)
	require.NoError(t, err)
	limited := WithDailyReportWorkerBudget(ctx, func(c context.Context) error {
		var partial consumptionDaily
		if e := db.Where("day=? AND customer_rows=?", s.day, batchSize).Limit(1).Find(&partial).Error; e != nil {
			return e
		}
		if partial.Day != 0 {
			return ErrDailyReportResourcePressure
		}
		return c.Err()
	}, func(c context.Context, n int) error { return c.Err() }, func() int { return 800 })
	_, err = w.runRebuild(limited, time.Now().Add(time.Minute))
	require.ErrorIs(t, err, ErrDailyReportResourcePressure)
	var head consumptionDay
	require.NoError(t, db.First(&head).Error)
	assert.Zero(t, head.PublishedAt)
	_, err = w.runRebuild(ctx, time.Now().Add(time.Minute))
	require.NoError(t, err)
	var daily consumptionDaily
	require.NoError(t, publishedConsumption(db, s.day).Where("customer_rows=?", logCount).Take(&daily).Error)
	assert.Equal(t, testQuota(int64(logCount*10)), daily.FinalQuota)
	var after []consumptionOpen
	require.NoError(t, db.Find(&after).Error)
	assert.Equal(t, opens, after)
}

func TestConsumptionRebuildSources(t *testing.T) {
	ctx, db, w, s := consumptionDayFixture(t, "sqlite")
	require.NoError(t, db.Migrator().CreateTable(&User{}))
	require.NoError(t, db.Create(&User{Id: 9, Username: "root", Status: common.UserStatusEnabled, Role: common.RoleRootUser}).Error)
	cache := ArkPrefixCache{ID: ArkSessionCacheIDPrefix + "r", UserID: 8, TokenID: 3, ChannelID: 2, Model: "m", CreatedAt: s.day + 5, InferenceSettledAt: s.day + 15, InferenceQuota: 33, InferenceLog: `{"admin_info":{"statement_original_quota":40}}`, StorageExpr: "hour"}
	require.NoError(t, db.Create(&cache).Error)
	hour := ArkPrefixCacheHour{CacheID: cache.ID, HourStart: s.day, Tokens: 20, Quota: 14, SettledAt: s.day + 3600}
	require.NoError(t, db.Create(&hour).Error)
	job := BatchJob{Id: "a", UserId: 7, AppID: 3, ChannelId: 2, PublicModel: "batch", UpstreamStatus: "completed", CompletedAt: s.day + 7200, SettleState: BatchSettleSettled, FrozenSnapshot: `{"expr":"  p  "}`}
	require.NoError(t, db.Create(&job).Error)
	require.NoError(t, db.Create(&BatchJobLine{Id: 1, JobId: job.Id, CustomId: "first", Status: "completed", FinalQuota: 30, InputTokens: 50}).Error)
	require.NoError(t, w.build(ctx, s.day, s.day+100000, readConsumptionPage))
	var before []consumptionDetail
	require.NoError(t, db.Order("identity_id").Find(&before).Error)
	require.Len(t, before, 3)
	require.NoError(t, db.Model(&cache).Updates(map[string]any{"inference_log": "", "storage_expr": "new"}).Error)
	require.NoError(t, db.Create(&Log{Id: 8, CreatedAt: cache.CreatedAt, RequestId: "ark-session:r", UserId: 8, TokenId: 3, Type: LogTypeConsume, Other: `{"admin_info":{"statement_original_quota":40}}`}).Error)
	_, err := queueConsumptionRebuild(db, 9, s.day)
	require.NoError(t, err)
	_, err = w.runRebuild(ctx, time.Now().Add(time.Minute))
	require.NoError(t, err)
	var daily consumptionDaily
	require.NoError(t, publishedConsumption(db, s.day).Where("user_id=8").Take(&daily).Error)
	assert.Positive(t, daily.CustomerRows)
	assert.Equal(t, common.GetPointer(int64(20)), daily.Customer.TokenHours)
	var after []consumptionDetail
	require.NoError(t, db.Order("identity_id").Find(&after).Error)
	require.Len(t, after, len(before))
	for i, d := range after {
		assert.Equal(t, before[i].PricingSnapshotID, d.PricingSnapshotID)
		if d.Group.UserID == 8 && d.Customer.Calls > 0 {
			assert.EqualValues(t, 8, d.SourceID)
			assert.Equal(t, testQuota(33), d.FinalQuota)
			assert.Equal(t, testQuota(40), d.OriginalQuota)
		}
	}
	require.NoError(t, db.Model(&job).Update("user_id", 8).Error)
	_, err = queueConsumptionRebuild(db, 9, s.day)
	require.NoError(t, err)
	_, err = w.runRebuild(ctx, time.Now().Add(time.Minute))
	require.NoError(t, err)
	risk, err := ConsumptionOwnershipRisk(ctx, db, s.day, s.day+86400, 7)
	require.NoError(t, err)
	assert.True(t, risk)
	var h consumptionDay
	require.NoError(t, db.First(&h).Error)
	assert.Zero(t, h.PublishedAt)
}

func TestConsumptionRebuildRetainsReceiptAndRestoresCustomerQuota(t *testing.T) {
	ctx, db, _, w, s := consumptionReaderFixture(t, "parallel")
	require.NoError(t, db.Migrator().CreateTable(&UpstreamUsageReceipt{}))
	require.NoError(t, db.Model(&User{}).Where("id=?", 9).Update("role", common.RoleRootUser).Error)
	log, _ := consumptionTestLog(t, s.day, 1, 80)
	log.Other = `{"admin_info":{"statement_original_quota":100,"usage_billing_path":"upstream"}}`
	require.NoError(t, db.Create(&log).Error)
	fact, err := (consumptionLogRow{Log: log}).fact(log.TokenId, nil)
	require.NoError(t, err)
	require.NotNil(t, fact)
	fact.Line.FinalQuota, fact.Line.OriginalQuota = nil, nil
	fact.Line.Waiting = waitReceipt
	publishConsumptionDay(t, ctx, w, s, *fact)
	var before consumptionOpen
	require.NoError(t, db.Take(&before).Error)

	job, err := queueConsumptionRebuild(db, 9, s.day)
	require.NoError(t, err)
	worked, err := w.runRebuild(ctx, time.Now().Add(time.Minute))
	require.NoError(t, err)
	require.True(t, worked)
	var result consumptionRebuild
	require.NoError(t, db.First(&result, job.RebuildID).Error)
	require.Equal(t, "published", result.Status, result.Failure)
	var after consumptionOpen
	require.NoError(t, db.Take(&after).Error)
	assert.Equal(t, before, after)
	var detail consumptionDetail
	require.NoError(t, db.Take(&detail).Error)
	assert.Equal(t, waitReceipt, detail.Waiting)
	assert.Equal(t, fact.Line.Upstream, detail.Upstream)
	assert.Equal(t, testQuota(80), detail.FinalQuota)
	assert.Equal(t, testQuota(100), detail.OriginalQuota)
	var daily consumptionDaily
	require.NoError(t, publishedConsumption(db, s.day).Take(&daily).Error)
	assert.Equal(t, testQuota(80), daily.FinalQuota)
	assert.Equal(t, testQuota(100), daily.OriginalQuota)
	assert.Zero(t, daily.MissingAmount)
	assert.Zero(t, daily.MissingOriginal)
}
