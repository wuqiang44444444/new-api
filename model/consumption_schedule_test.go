package model

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConsumptionScheduleDatabase(t *testing.T) {
	ctx, db, _, s := consumptionDayFixture(t, "parallel")
	require.NoError(t, db.Migrator().CreateTable(&Setup{}, &UpstreamUsageReceipt{}, &UpstreamUsageBinding{}))
	yesterday := s.day
	history := yesterday - 3*billingReportDaySeconds
	now := yesterday + 86400 + dailyReportCloseDelay
	require.NoError(t, db.Create(&Setup{InitializedAt: history + 7}).Error)
	log, _ := consumptionTestLog(t, yesterday, 1, 80)
	require.NoError(t, db.Create(&log).Error)
	old, _ := consumptionTestLog(t, history, 2, 43)
	require.NoError(t, db.Create(&old).Error)
	task := Task{ID: 33, UserId: 10, AppID: 3, ChannelId: 2, TaskID: "scheduled", Status: TaskStatusSuccess, FinishTime: yesterday + 55, Quota: 200, BillingState: TaskBillingStateDebt, Properties: Properties{OriginModelName: "task"}, PrivateData: TaskPrivateData{AsyncBilling: &TaskAsyncBillingContext{}, BillingContext: &TaskBillingContext{PerCallBilling: true, ModelPrice: 0.01, GroupRatio: 1}}}
	require.NoError(t, db.Create(&task).Error)
	require.True(t, UsesTaskBillingDelivery(&task))
	hold := TaskBillingDelivery{TaskRowID: task.ID, Event: "create", BeforeQuota: 0, AfterQuota: 200, CreatedAt: yesterday + 1, DeliveredAt: yesterday + 2}
	require.NoError(t, db.Create(&hold).Error)
	run := func(ctx context.Context) error {
		return RunConsumptionPass(ctx, UsageReportTaskType, "owner", now, 15*time.Second)
	}
	require.ErrorIs(t, run(t.Context()), ErrDailyReportDeferred)
	require.ErrorIs(t, RunConsumptionPass(ctx, UsageReportTaskType, "lost", now, 15*time.Second), ErrSystemTaskLockLost)
	require.NoError(t, run(ctx))
	var dates []int64
	require.NoError(t, db.Model(&consumptionDay{}).Where("published_at>0").Pluck("day", &dates).Error)
	assert.Equal(t, []int64{yesterday}, dates)
	var group consumptionDaily
	require.NoError(t, db.Where("day=? AND user_id=7", yesterday).Take(&group).Error)
	assert.Zero(t, group.MissingAmount)
	assert.Equal(t, log.TokenId, group.AppID)
	require.NoError(t, db.Model(&Task{}).Where("id=?", task.ID).Updates(map[string]any{"billing_state": TaskBillingStateSettled, "quota": 138}).Error)
	adjust := TaskBillingDelivery{TaskRowID: task.ID, Event: "adjustment", BeforeQuota: 200, AfterQuota: 138, CreatedAt: yesterday + 67, DeliveredAt: yesterday + 70}
	require.NoError(t, db.Create(&adjust).Error)
	require.NoError(t, run(ctx))
	var paid consumptionDaily
	require.NoError(t, db.Where("day=? AND user_id=10", yesterday).Take(&paid).Error)
	assert.Zero(t, paid.MissingAmount)
	assert.Equal(t, testQuota(138), paid.FinalQuota)
	var historical consumptionDaily
	require.NoError(t, db.Where("day=?", history).Take(&historical).Error)
	assert.Zero(t, historical.MissingAmount)
	var progress consumptionProgress
	require.NoError(t, db.Take(&progress).Error)
	assert.Equal(t, yesterday+billingReportDaySeconds, progress.NextDay, "three historical dates published under the same lease")
	late, _ := consumptionTestLog(t, history, 3, 11)
	late.UserId = 19
	require.NoError(t, db.Create(&late).Error)
	require.NoError(t, run(ctx))
	var n int64
	require.NoError(t, db.Model(&consumptionDaily{}).Where("day=? AND user_id=?", history, 19).Count(&n).Error)
	assert.Zero(t, n)
	var logs []Log
	require.NoError(t, db.Order("id").Find(&logs).Error)
	assert.Equal(t, []Log{log, old, late}, logs)
}

func TestConsumptionSessionScopedToStoredOwner(t *testing.T) {
	ctx, db, _, s := consumptionDayFixture(t, "parallel")
	caches := []consumptionSessionRow{
		{ArkPrefixCache: ArkPrefixCache{ID: ArkSessionCacheIDPrefix + "aaa", UserID: 7, TokenID: 2, CreatedAt: s.day, InferenceSettledAt: s.day + 1}},
		{ArkPrefixCache: ArkPrefixCache{ID: ArkSessionCacheIDPrefix + "bbb", UserID: 8, TokenID: 3, CreatedAt: s.day, InferenceSettledAt: s.day + 1}},
	}
	logs := []Log{
		{UserId: 7, RequestId: "ark-session:aaa", CreatedAt: s.day},
		{UserId: 7, RequestId: "ark-session:aaa", CreatedAt: s.day},
		{UserId: 8, TokenId: 3, RequestId: "ark-session:bbb", CreatedAt: s.day},
	}
	require.NoError(t, db.Create(&logs).Error)
	owners, err := consumptionSessionLogs(ctx, caches)
	require.NoError(t, err)
	assert.Nil(t, owners[caches[0].ID])
	require.NotNil(t, owners[caches[1].ID])
	assert.Equal(t, logs[2].Id, owners[caches[1].ID].Id)
}

func TestConsumptionScheduleCrossYear(t *testing.T) {
	ctx, db, _, s := consumptionDayFixture(t, "parallel")
	require.NoError(t, db.Migrator().CreateTable(&Setup{}, &User{}, &UpstreamUsageReceipt{}, &UpstreamUsageBinding{}))
	december, january := s.day, s.day+86400
	now := january + 86400 + dailyReportCloseDelay
	user := User{Id: 7, Username: "calendar", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 913, UsedQuota: 80}
	require.NoError(t, db.Create(&user).Error)
	task := Task{ID: 45, UserId: 7, AppID: 3, ChannelId: 2, TaskID: "year", Status: TaskStatusSuccess, SubmitTime: december + 80000, FinishTime: january + 10, BillingState: TaskBillingStateSettled, Quota: 80, Properties: Properties{OriginModelName: "video"}, PrivateData: TaskPrivateData{AsyncBilling: &TaskAsyncBillingContext{}, BillingContext: &TaskBillingContext{PerCallBilling: true, ModelPrice: 0.01, GroupRatio: 1}}}
	events := []TaskBillingDelivery{
		{TaskRowID: task.ID, Event: "create", AfterQuota: 100, CreatedAt: task.SubmitTime, DeliveredAt: task.SubmitTime + 1},
		{TaskRowID: task.ID, Event: "adjustment", BeforeQuota: 100, AfterQuota: 80, CreatedAt: task.FinishTime, DeliveredAt: task.FinishTime + 1},
	}
	require.NoError(t, db.Create(&task).Error)
	require.NoError(t, db.Create(&events).Error)
	reader := NewConsumptionReader(db, december)
	f := ConsumptionFilter{Start: december, End: january + 86400, Group: "total", View: "self"}
	for _, want := range []string{"not_started", "published", "published"} {
		require.NoError(t, RunConsumptionPass(ctx, UsageReportTaskType, "owner", now, 15*time.Second))
		pin, err := reader.Select(ctx, user.Id, f, now)
		require.NoError(t, err)
		require.Len(t, pin.Calendar, 2)
		assert.Equal(t, want, pin.Calendar[0].Status)
		assert.Equal(t, "published", pin.Calendar[1].Status)
		page, _, err := reader.Read(ctx, user.Id, pin, ConsumptionCursor{}, 25, &ConsumptionNames{})
		require.NoError(t, err)
		require.Len(t, page.Rows, 1)
		require.NotNil(t, page.Rows[0].Charge)
		assert.Empty(t, page.Rows[0].Charge.Amounts)
	}
	var saved []TaskBillingDelivery
	require.NoError(t, db.Order("id").Find(&saved).Error)
	assert.Equal(t, events, saved)
	var wallet User
	require.NoError(t, db.Take(&wallet, user.Id).Error)
	assert.Equal(t, user.Quota, wallet.Quota)
	assert.Equal(t, user.UsedQuota, wallet.UsedQuota)
	var cursor consumptionProgress
	require.NoError(t, db.Take(&cursor).Error)
	assert.Equal(t, january+86400, cursor.NextDay)
}

func TestConsumptionHistoryDefersUnderPressureAndResumes(t *testing.T) {
	ctx, db, _, s := consumptionDayFixture(t, "sqlite")
	require.NoError(t, db.Migrator().CreateTable(&Setup{}, &UpstreamUsageReceipt{}, &UpstreamUsageBinding{}))
	first := s.day - 3*billingReportDaySeconds
	require.NoError(t, db.Create(&Setup{InitializedAt: first}).Error)
	now := s.day + billingReportDaySeconds + dailyReportCloseDelay
	run := func(c context.Context) error {
		return RunConsumptionPass(c, UsageReportTaskType, "owner", now, 15*time.Second)
	}
	require.NoError(t, run(ctx))
	// Reject the first read after the first historical checkpoint is published.
	limited := WithDailyReportWorkerBudget(ctx, func(context.Context) error {
		var n int64
		if err := db.Model(&consumptionDay{}).Where("day=? AND published_at>0", first).Count(&n).Error; err != nil {
			return err
		}
		if n != 0 {
			return ErrDailyReportResourcePressure
		}
		return nil
	}, func(context.Context, int) error { return nil }, nil)
	require.ErrorIs(t, run(limited), ErrDailyReportResourcePressure)
	var dates []int64
	require.NoError(t, db.Model(&consumptionDay{}).Where("published_at>0").Order("day").Pluck("day", &dates).Error)
	assert.Equal(t, []int64{first, s.day}, dates)
	now++
	require.NoError(t, run(ctx))
	// The remaining historical days share the normal worker budget.
	var count int64
	require.NoError(t, db.Model(&consumptionDay{}).Where("published_at>0").Count(&count).Error)
	assert.EqualValues(t, 4, count)
}

func TestConsumptionHistoryMonthConflict(t *testing.T) {
	ctx, db, _, s := consumptionDayFixture(t, "parallel")
	pg, err := consumptionPartitioned(db)
	require.NoError(t, err)
	if !pg {
		t.Skip("requires PostgreSQL partitions")
	}
	require.NoError(t, db.Migrator().CreateTable(&UpstreamUsageReceipt{}, &UpstreamUsageBinding{}))
	first := time.Date(2026, 11, 30, 0, 0, 0, 0, UsageAnalyticsZone()).Unix()
	now := s.day + 86400 + dailyReportCloseDelay
	require.NoError(t, db.Create(&consumptionProgress{ID: 1, FirstDay: first, NextDay: first}).Error)
	require.NoError(t, db.Create(&consumptionDay{Day: s.day, PublishedAt: now}).Error)
	require.NoError(t, db.Exec("CREATE TABLE consumption_details_202611 (id bigint)").Error)
	run := func(window time.Duration) error {
		return RunConsumptionPass(ctx, UsageReportTaskType, "owner", now, window)
	}
	require.ErrorIs(t, run(15*time.Second), errConsumptionPartition)
	var published []int64
	require.NoError(t, db.Model(&consumptionDay{}).Order("day").Pluck("day", &published).Error)
	assert.Equal(t, []int64{first + 86400, s.day}, published)
	var progress consumptionProgress
	require.NoError(t, db.Take(&progress).Error)
	assert.Equal(t, first, progress.NextDay)
	require.NoError(t, db.Exec("ALTER TABLE consumption_details_202611 RENAME TO unrelated").Error)
	require.NoError(t, run(0))
	require.NoError(t, db.Take(&progress).Error)
	assert.Equal(t, first+2*86400, progress.NextDay)
}
