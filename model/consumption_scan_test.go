package model

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConsumptionSupplement(t *testing.T) {
	ctx, db, w, s := consumptionDayFixture(t, "sqlite")
	day := s.day
	task := Task{ID: 1, UserId: 7, AppID: 3, ChannelId: 2, TaskID: "initial", Status: TaskStatusSuccess, FinishTime: day + 1, Quota: 50, BillingState: TaskBillingStateSettled}
	require.NoError(t, db.Create(&task).Error)
	require.NoError(t, w.build(ctx, day, day+100000, readConsumptionPage))
	require.NoError(t, db.Model(&task).Update("quota", 150).Error)
	task.ID, task.TaskID, task.Quota = 2, "later", 30
	require.NoError(t, db.Create(&task).Error)
	now := day + consumptionSupplementDelay
	h, err := w.next(ctx, day+2*86400, now-1)
	require.NoError(t, err)
	assert.Zero(t, h.Day)
	h, err = w.next(ctx, day+2*86400, now)
	require.NoError(t, err)
	require.Equal(t, day, h.Day)
	require.Equal(t, consumptionTasks, h.Source)
	page, err := readConsumptionPage(ctx, h, 1)
	require.NoError(t, err)
	assert.Empty(t, page.Rows)
	assert.EqualValues(t, 1, page.Next.RowID)
	_, err = w.publishPage(ctx, h, page, now)
	require.NoError(t, err)
	h, err = w.next(ctx, day+2*86400, now)
	require.NoError(t, err)
	require.NoError(t, w.buildDay(ctx, h, now, time.Now(), readConsumptionPage))
	var d consumptionDaily
	require.NoError(t, db.Take(&d).Error)
	assert.Zero(t, d.MissingAmount)
	assert.Equal(t, testQuota(80), d.FinalQuota)
	assert.EqualValues(t, 2, d.Customer.Calls)
	h, err = w.next(ctx, day+2*86400, now)
	require.NoError(t, err)
	assert.Zero(t, h.Day)
}

func TestConsumptionAdaptiveBatchSupplementResumes(t *testing.T) {
	ctx, db, w, s := consumptionDayFixture(t, "parallel")
	day := s.day
	firstLimit, nextLimit := 50, 25
	if FastLocalConsumptionReports {
		firstLimit, nextLimit = 100, 100
	}
	job := BatchJob{Id: "a", UserId: 7, AppID: 3, ChannelId: 2, PublicModel: "batch", UpstreamStatus: "completed", CompletedAt: day + 10, SettleState: BatchSettleSettled}
	require.NoError(t, db.Create(&job).Error)
	lines := make([]BatchJobLine, 0, firstLimit)
	for id := 1; id <= firstLimit; id++ {
		lines = append(lines, BatchJobLine{Id: int64(id), JobId: job.Id, CustomId: strconv.Itoa(id), Status: "completed", FinalQuota: 10})
	}
	require.NoError(t, db.Create(&lines).Error)
	require.NoError(t, w.build(ctx, day, day+billingReportDaySeconds+dailyReportCloseDelay, readConsumptionPage))
	var initial consumptionDay
	require.NoError(t, db.Where("day=?", day).Take(&initial).Error)
	require.Positive(t, initial.PublishedAt)

	job.Id = "b"
	require.NoError(t, db.Create(&job).Error)
	require.NoError(t, db.Create(&[]BatchJobLine{
		{Id: int64(firstLimit + 1), JobId: "a", CustomId: "late-a", Status: "completed", FinalQuota: 30},
		{Id: int64(firstLimit + 2), JobId: "b", CustomId: "late-b", Status: "completed", FinalQuota: 40},
	}).Error)
	require.NoError(t, db.Model(&BatchJobLine{}).Where("id=?", 1).Update("final_quota", 99).Error)

	rate := 50
	ctx = WithDailyReportWorkerBudget(ctx, func(c context.Context) error { return c.Err() },
		func(c context.Context, _ int) error { return c.Err() }, func() int { return rate })
	wantCursor := consumptionCursor{Reference: "a", RowID: int64(firstLimit)}
	var batchLimits []int
	pause := true
	read := func(c context.Context, h consumptionDay, limit int) (consumptionPage, error) {
		page, err := readConsumptionPage(c, h, limit)
		if h.Source == consumptionBatches && err == nil {
			batchLimits = append(batchLimits, limit)
			rate = 25
			if pause && h.Cursor == wantCursor {
				require.Len(t, page.Rows, 1)
				pause = false
				PauseBillingStatements()
			}
		}
		return page, err
	}
	now := day + consumptionSupplementDelay
	// Start after yesterday so this pass selects the due supplement.
	first := day + 2*billingReportDaySeconds
	require.ErrorIs(t, w.build(ctx, first, now, read), ErrBillingStatementMaintenanceActive)
	assert.Equal(t, []int{firstLimit, nextLimit}, batchLimits)
	var checkpoint consumptionDay
	require.NoError(t, db.Where("day=?", day).Take(&checkpoint).Error)
	assert.Equal(t, consumptionBatches, checkpoint.Source)
	assert.Equal(t, wantCursor, checkpoint.Cursor)
	assert.Equal(t, initial.PublishedAt, checkpoint.PublishedAt)
	var count int64
	require.NoError(t, db.Model(&consumptionDetail{}).Count(&count).Error)
	assert.EqualValues(t, firstLimit, count)

	statementPause.Store(false)
	require.NoError(t, w.build(ctx, first, now, read))
	require.NoError(t, db.Where("day=?", day).Take(&checkpoint).Error)
	assert.Equal(t, consumptionHours+1, checkpoint.Source)
	assert.Equal(t, initial.PublishedAt, checkpoint.PublishedAt)
	var totals consumptionDaily
	require.NoError(t, db.Take(&totals).Error)
	assert.EqualValues(t, firstLimit+2, totals.Customer.Calls)
	assert.Equal(t, testQuota(int64(firstLimit)*10+70), totals.FinalQuota)
	var late []consumptionDetail
	require.NoError(t, db.Where("source_id>?", firstLimit).Order("source_id").Find(&late).Error)
	require.Len(t, late, 2)
	assert.Equal(t, testQuota(30), late[0].FinalQuota)
	assert.Equal(t, testQuota(40), late[1].FinalQuota)
}

func TestConsumptionCurrentReferenceOnlyForMissingRule(t *testing.T) {
	ctx, db, w, s := consumptionDayFixture(t, "sqlite")
	settings := config.GlobalConfig.Get("billing_setting").(*billing_setting.BillingSetting)
	saved := *settings
	t.Cleanup(func() { *settings = saved })
	*settings = billing_setting.BillingSetting{BillingMode: map[string]string{"model": "tiered_expr"}, BillingExpr: map[string]string{"model": "p * 7"}}
	_, f := consumptionTestLog(t, s.day, 1, 50)
	_, damaged := consumptionTestLog(t, s.day, 2, 50)
	damaged.ExpressionRecorded = true
	publishConsumptionDay(t, ctx, w, s, f, damaged)
	settings.BillingExpr["model"] = "p * 99"
	added, err := insertConsumption(db, f)
	require.NoError(t, err)
	assert.False(t, added)
	var prices []consumptionPricingSnapshot
	require.NoError(t, db.Find(&prices).Error)
	require.Len(t, prices, 1)
	assert.True(t, prices[0].Current)
	assert.Equal(t, "p * 7", prices[0].Expression)
	var row consumptionDetail
	require.NoError(t, db.Where("source_id=2").Take(&row).Error)
	assert.Nil(t, row.PricingSnapshotID)
}

func TestConsumptionFirstNonLogCheckpoint(t *testing.T) {
	for _, early := range []bool{true, false} {
		ctx, _, w, day := consumptionTestWorker(t, "sqlite")
		at := day + consumptionSupplementDelay
		empty, err := w.next(ctx, day+86400, day+86400+4*3600)
		require.NoError(t, err)
		assert.Zero(t, empty.Day, "a fresh installation must not publish yesterday")
		head, err := w.publishPage(ctx, consumptionDay{Day: day, Source: consumptionLogs}, consumptionPage{Done: true}, at-1)
		require.NoError(t, err)
		if early {
			_, err = w.publishPage(ctx, head, consumptionPage{Next: consumptionCursor{RowID: 7}}, at-1)
			require.NoError(t, err)
		}
		head, err = w.next(ctx, day, at-1)
		require.NoError(t, err)
		require.NoError(t, w.buildDay(ctx, head, at, time.Now(), consumptionInputPage()))
		next, err := w.next(ctx, day+2*86400, at)
		require.NoError(t, err)
		if early {
			assert.Equal(t, day, next.Day)
		} else {
			assert.Zero(t, next.Day)
		}
	}
}

func TestConsumptionBatchAndCachePages(t *testing.T) {
	ctx, db, w, s := consumptionDayFixture(t, "parallel")
	job := BatchJob{Id: "a", UserId: 7, AppID: 3, ChannelId: 2, PublicModel: "batch", UpstreamStatus: "completed", CompletedAt: s.day + 7200, SettleState: BatchSettleSettled, TargetQuota: common.GetPointer(31), FrozenSnapshot: `{"expr":"  p  ","group_ratio":0}`}
	require.NoError(t, db.Create(&job).Error)
	line := BatchJobLine{Id: 1, JobId: job.Id, CustomId: "first", Status: "completed", FinalQuota: 30, InputTokens: 50}
	require.NoError(t, db.Create(&line).Error)
	cache := ArkPrefixCache{ID: "a", UserID: 8, TokenID: 3, ChannelID: 2, Model: "m", Username: "recorded customer", TokenName: "original key", InputTokens: 100, ReadTokens: 5, OutputTokens: 13, InferenceQuota: 33, InferenceSettledAt: s.day + 15, InferenceLog: `{}`, StorageExpr: "hour"}
	require.NoError(t, db.Create(&cache).Error)
	hour := ArkPrefixCacheHour{CacheID: "a", HourStart: s.day, Tokens: 20, Quota: 14, SettledAt: s.day + 3600}
	require.NoError(t, db.Create(&hour).Error)
	batch, err := readConsumptionBatch(db, consumptionDay{Day: s.day, Source: consumptionBatches}, 1)
	require.NoError(t, err)
	require.Len(t, batch.Rows, 1)
	assert.Equal(t, "  p  ", batch.Rows[0].Expression)
	assert.Equal(t, common.GetPointer(0.0), batch.Rows[0].Line.GroupRatio)
	assert.Nil(t, batch.Rows[0].Line.Customer.Read)
	require.NoError(t, w.build(ctx, s.day, s.day+100000, readConsumptionPage))
	late := ArkPrefixCacheHour{CacheID: cache.ID, Evidence: "late", HourStart: s.day + 3600, Tokens: 7, Quota: 4, SettledAt: s.day + 100001}
	require.NoError(t, db.Create(&late).Error)
	line.Id, line.CustomId, line.FinalQuota = 2, "later", 15
	require.NoError(t, db.Create(&line).Error)
	require.NoError(t, w.build(ctx, s.day+2*86400, s.day+consumptionSupplementDelay, readConsumptionPage))
	var rows []consumptionDaily
	require.NoError(t, db.Order("user_id").Find(&rows).Error)
	require.Len(t, rows, 2)
	assert.EqualValues(t, 2, rows[0].Customer.Calls)
	assert.Zero(t, rows[0].MissingAmount)
	assert.Equal(t, testQuota(45), rows[0].FinalQuota)
	assert.Positive(t, rows[1].CustomerNameID)
	assert.Positive(t, rows[1].TokenNameID)
	assert.EqualValues(t, 1, rows[1].Customer.Calls)
	assert.Nil(t, rows[1].Customer.Input)
	assert.Nil(t, rows[1].Usage.PromptTokens)
	assert.Nil(t, rows[1].Customer.Read)
	assert.NotNil(t, rows[1].Customer.TokenHours)
	assert.Equal(t, common.GetPointer(int64(27)), rows[1].Customer.TokenHours)
	assert.Zero(t, rows[1].MissingAmount)
	assert.Equal(t, testQuota(51), rows[1].FinalQuota)
	assert.Equal(t, testQuota(18), rows[1].StorageQuota)
}

func TestConsumptionTaskOptionalInput(t *testing.T) {
	ctx, db, w, s := consumptionDayFixture(t, "parallel")
	for i, user := range []int{7, 8} {
		task := Task{ID: int64(i + 1), UserId: user, AppID: 3, ChannelId: 4, TaskID: string(rune('a' + i)), Status: TaskStatusSuccess, FinishTime: s.day + 10, Quota: 80 + i, BillingState: TaskBillingStateSettled}
		require.NoError(t, db.Create(&task).Error)
	}
	require.NoError(t, db.Model(&Task{}).Where("id=1").UpdateColumn("properties", `{"input":{"historical":true},"origin_model_name":"image"}`).Error)
	require.NoError(t, db.Model(&Task{}).Where("id=1").UpdateColumn("private_data", `{"async_billing":{"actual_usage_reported":true,"actual_tokens":123,"estimated_tokens":"old"}}`).Error)
	require.NoError(t, w.build(ctx, s.day, s.day+100000, readConsumptionPage))
	var daily []consumptionDaily
	require.NoError(t, db.Order("user_id").Find(&daily).Error)
	require.Len(t, daily, 2)
	assert.Equal(t, common.GetPointer(int64(123)), daily[0].Upstream.TaskTokens)
	for i, d := range daily {
		assert.Equal(t, 7+i, d.UserID)
		assert.Zero(t, d.MissingAmount)
		assert.Equal(t, testQuota(int64(80+i)), d.FinalQuota)
	}
}

func TestConsumptionBatchReportedMeters(t *testing.T) {
	var p consumptionPage
	p.batch(consumptionDay{}, BatchJob{Id: "job", SettleState: BatchSettleSettled, FrozenSnapshot: `{"adapter_version":"azure_batch_v1"}`}, []consumptionBatchRow{
		{BatchJobLine: BatchJobLine{Id: 1, CustomId: "a", Status: "completed", InputTokens: 1000, CachedTokens: 800, OutputTokens: 500, FinalQuota: 40}},
	})
	require.Len(t, p.Rows, 1)
	l := p.Rows[0].Line
	assert.Equal(t, common.GetPointer(int64(1000)), l.Upstream.Input)
	assert.Equal(t, common.GetPointer(int64(800)), l.Upstream.Read)
	assert.Nil(t, l.Customer.Input)
	assert.Nil(t, l.Customer.Read)
	assert.Equal(t, common.GetPointer(int64(1000)), l.Usage.PromptTokens)
	assert.Equal(t, common.GetPointer(int64(800)), l.Usage.CacheReadTokens)
	require.NotNil(t, l.Customer.Output)
	assert.Equal(t, "500", l.Customer.Output.String())
	assert.Equal(t, testQuota(40), l.FinalQuota)
}
