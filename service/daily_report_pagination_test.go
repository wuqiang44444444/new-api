package service

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDailyReportPaginatesWhenPressureRisesAfterReservation(t *testing.T) {
	if model.FastLocalConsumptionReports {
		t.Skip("the local fast build uses fixed pages")
	}
	db := setupBillingServiceTestDB(t)
	previousPath := common.SQLitePath
	common.SQLitePath = db.Dialector.(*sqlite.Dialector).DSN
	t.Cleanup(func() { common.SQLitePath = previousPath })
	t.Setenv("SQL_DSN", "local")
	require.NoError(t, db.AutoMigrate(&model.SystemTask{}, &model.SystemTaskLock{}, &model.SystemInstance{},
		&model.CustomerExportJob{}, &model.ResourceAlertEpisode{}, &model.ResourceAlertDelivery{},
		&model.BatchJob{}, &model.ArkPrefixCache{}, &model.ArkPrefixCacheHour{}))

	day := time.Date(2026, 11, 1, 0, 0, 0, 0, model.UsageAnalyticsZone())
	now := day.Add(27 * time.Hour)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	require.NoError(t, model.PrepareConsumption(ctx, db, db, now))
	require.NoError(t, db.Exec("INSERT INTO consumption_progresses (id, first_day, next_day) VALUES (1, ?, ?)", day.Unix(), day.Unix()).Error)
	task, err := model.CreateSystemTask(model.UsageReportTaskType, nil, nil)
	require.NoError(t, err)
	const runner = "adaptive-page-test"
	_, claimed, err := model.ClaimSystemTask(task.ID, task.Type, runner, common.GetTimestamp()+60)
	require.NoError(t, err)
	require.True(t, claimed)
	ctx, closeSource, err := model.OpenUsageReportSource(ctx)
	require.NoError(t, err)
	defer closeSource()

	logs := make([]model.Log, 76)
	for i := range logs {
		logs[i] = model.Log{Id: i + 1, Type: model.LogTypeConsume, CreatedAt: day.Unix() + 1,
			UserId: 7, TokenId: 5, ChannelId: 2, ModelName: "model", RequestId: "synthetic-" + strconv.Itoa(i+1), Quota: 10}
	}
	require.NoError(t, db.Create(&logs).Error)

	// Advance virtual request samples at 1,000 RPM. Only latency changes at the write gate.
	const requestsPerMinute = 1000
	var foreground reportForegroundWindow
	var snapshot common.ReportForegroundSnapshot
	counter := &snapshot.Operations[common.ReportForegroundRequest]
	foreground.observe(now, snapshot, true)
	var second int64
	sample := func(latencyMS int64) reportAdmissionDecision {
		second++
		completed := second * requestsPerMinute / 60
		counter.Milliseconds += (completed - counter.Completed) * latencyMS
		counter.Completed = completed
		at := now.Add(time.Duration(second) * time.Second)
		return reportAdmissionDecision{at: at, pressure: foreground.observe(at, snapshot, true)}
	}
	for range 46 {
		require.Equal(t, reportHealthy, sample(8).pressure)
	}

	var budget dailyReportBudget
	var decision reportAdmissionDecision
	var committedCursors []int64
	budget.admission = func(context.Context) reportAdmissionDecision {
		if budget.nextWriteAt.IsZero() {
			return decision
		}
		var cursor int64
		require.NoError(t, db.Table("consumption_days").Where("day = ?", day.Unix()).Select("row_id").Scan(&cursor).Error)
		if second == 59 {
			// The first reservation already succeeded. The shared execution slot
			// is rechecking admission before the page can enter its transaction.
			require.Zero(t, cursor)
			decision = sample(25)
			require.Equal(t, reportReduce, decision.pressure)
		}
		if cursor > 0 && (len(committedCursors) == 0 || cursor != committedCursors[len(committedCursors)-1]) {
			committedCursors = append(committedCursors, cursor)
		}
		return decision
	}
	for range 13 {
		decision = sample(8)
		require.NoError(t, budget.validationGate(ctx))
	}
	require.Equal(t, 58, budget.writeRate())

	work := model.WithLowPriorityDailyReport(budget.withWorkerContext(context.WithValue(ctx, dailyReportResumableWorkKey{}, true)))
	require.NoError(t, model.RunConsumptionPass(work, task.TaskID, runner, now.Unix(), systemTaskSchedulerInterval))
	assert.EqualValues(t, requestsPerMinute, counter.Completed)
	assert.Equal(t, 29, budget.writeRate())
	assert.Equal(t, []int64{27, 2}, committedCursors, "the reserved page commits 50 rows and the next page reads 25")
	var publishedAt int64
	require.NoError(t, db.Table("consumption_days").Where("day = ?", day.Unix()).Select("published_at").Scan(&publishedAt).Error)
	assert.Positive(t, publishedAt)
	var totals struct {
		CustomerCalls int64
		FinalQuota    int64
	}
	require.NoError(t, db.Table("consumption_daily").Where("day = ?", day.Unix()).Take(&totals).Error)
	assert.EqualValues(t, len(logs), totals.CustomerCalls)
	assert.EqualValues(t, 760, totals.FinalQuota)
}
