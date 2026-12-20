package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDailyReportIsScheduledByDefaultForRelationalLogs(t *testing.T) {
	setupBillingServiceTestDB(t)
	main, logs := common.MainDatabaseType(), common.LogDatabaseType()
	t.Cleanup(func() { common.SetDatabaseTypes(main, logs) })
	common.SetDatabaseTypes(main, common.DatabaseTypeSQLite)
	require.True(t, (usageReportHandler{}).Enabled())
	common.SetDatabaseTypes(main, common.DatabaseTypeClickHouse)
	require.False(t, (usageReportHandler{}).Enabled())
}

func TestDailyReportSchedulerRespectsBuildInterval(t *testing.T) {
	db := setupBillingServiceTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.SystemTask{}, &model.SystemTaskLock{}))
	handler := usageReportHandler{}
	withSystemTaskRegistry(t, handler)
	require.True(t, handler.Enabled())
	interval, expectedCount := 30*time.Second, int64(1)
	if model.FastLocalConsumptionReports {
		interval, expectedCount = 0, 2
	}
	assert.Equal(t, interval, handler.Interval())

	runSystemTaskScheduler()
	latest, err := model.GetLatestSystemTask(handler.Type())
	require.NoError(t, err)
	require.NotNil(t, latest)
	_, claimed, err := model.ClaimSystemTask(latest.ID, handler.Type(), "runner", common.GetTimestamp()+60)
	require.NoError(t, err)
	require.True(t, claimed)
	runSystemTaskScheduler()
	assert.EqualValues(t, 1, countSystemTasks(t, handler.Type()))

	require.NoError(t, model.FinishSystemTask(latest.TaskID, "runner", model.SystemTaskStatusSucceeded, nil, ""))
	runSystemTaskScheduler()
	runSystemTaskScheduler()
	assert.Equal(t, expectedCount, countSystemTasks(t, handler.Type()))

	if !model.FastLocalConsumptionReports {
		// The finished run is due after 30 seconds, even before the old one-minute delay.
		require.NoError(t, db.Model(&model.SystemTask{}).Where("id = ?", latest.ID).
			Update("updated_at", common.GetTimestamp()-45).Error)
		runSystemTaskScheduler()
		runSystemTaskScheduler()
		assert.EqualValues(t, 2, countSystemTasks(t, handler.Type()))
	}
}

func TestReportForegroundPressureTracksTrafficAndLogCommit(t *testing.T) {
	now := time.Now()
	var window reportForegroundWindow
	var snapshot common.ReportForegroundSnapshot
	require.Equal(t, reportReduce, window.observe(now, snapshot, true))
	snapshot.Operations[common.ReportForegroundLog] = common.ReportForegroundCounters{Completed: 20, Milliseconds: 200}
	require.Equal(t, reportHealthy, window.observe(now.Add(time.Second), snapshot, true))
	snapshot.Active = 40
	snapshot.Operations[common.ReportForegroundLog] = common.ReportForegroundCounters{Completed: 40, Milliseconds: 510}
	assert.Equal(t, reportReduce, window.observe(now.Add(2*time.Second), snapshot, true))
	snapshot.Operations[common.ReportForegroundLog].Failed++
	assert.Equal(t, reportPause, window.observe(now.Add(3*time.Second), snapshot, true))
	assert.Equal(t, reportPause, window.observe(now.Add(3*time.Second), snapshot, true), "cached samples retain their pressure")
}

func TestReportForegroundLogTailSurfacesPressureWithStableRequestCount(t *testing.T) {
	now := time.Now()
	var window reportForegroundWindow
	var snapshot common.ReportForegroundSnapshot
	window.observe(now, snapshot, false)
	logs := &snapshot.Operations[common.ReportForegroundLog]
	logs.Completed, logs.Milliseconds, logs.Latency[2] = 100, 400, 100
	require.Equal(t, reportHealthy, window.observe(now.Add(time.Second), snapshot, true))
	require.Equal(t, 4*time.Millisecond, window.tail95[common.ReportForegroundLog])
	logs.Completed, logs.Milliseconds, logs.Latency[2], logs.Latency[5] = 200, 950, 194, 6
	require.Equal(t, reportPause, window.observe(now.Add(2*time.Second), snapshot, false))
	assert.Contains(t, window.pressure.reasons, "trigger=foreground_p95 operation=log_write sample=32ms baseline=4ms threshold=16ms completed=100")
	require.Equal(t, 4*time.Millisecond, window.tail95[common.ReportForegroundLog], "the background slowdown cannot raise the reference")
}

func TestReportForegroundTailReducesWorkBeforeTheAverageRises(t *testing.T) {
	for _, operation := range []common.ReportForegroundOperation{common.ReportForegroundRequest, common.ReportForegroundSettlement} {
		now := time.Now()
		var window reportForegroundWindow
		var snapshot common.ReportForegroundSnapshot
		window.observe(now, snapshot, false)
		counter := &snapshot.Operations[operation]
		counter.Completed, counter.Milliseconds, counter.Latency[0] = 34, 34, 34
		require.Equal(t, reportHealthy, window.observe(now.Add(time.Second), snapshot, true))
		counter.Completed, counter.Milliseconds, counter.Latency[0], counter.Latency[3] = 68, 74, 66, 2
		require.GreaterOrEqual(t, window.observe(now.Add(2*time.Second), snapshot, false), reportReduce)
	}
}

func TestReportRatesRampOncePerWindowAndRestartConservatively(t *testing.T) {
	var speed adaptiveReportRate
	now := time.Now()
	advance := func(seconds int, pressure reportPressure) int {
		return speed.advance(reportAdmissionDecision{pressure: pressure, at: now.Add(time.Duration(seconds) * time.Second)}, 1000, 16000)
	}
	assert.Equal(t, 1000, advance(0, reportHealthy))
	assert.Equal(t, 1000, advance(1, reportHealthy))
	assert.Equal(t, 1000, advance(2, reportHealthy))
	assert.Equal(t, 1250, advance(3, reportHealthy))
	assert.Equal(t, 1250, advance(3, reportHealthy))
	assert.Equal(t, 1000, advance(4, reportReduce))
	assert.Equal(t, 1000, advance(5, reportPause))
	assert.Equal(t, 1000, advance(30, reportHealthy))
}

func TestDailyReportDefersHistoricalWritesUnderSharedPressure(t *testing.T) {
	ctx := t.Context()
	now := time.Now()
	admission := reportAdmissionDecision{pressure: reportPause, at: now}
	budget := dailyReportBudget{
		admission: func(context.Context) reportAdmissionDecision { return admission },
	}
	require.ErrorIs(t, budget.pace(ctx, 100), model.ErrDailyReportResourcePressure)
	require.Zero(t, budget.nextWriteAt)
	admission = reportAdmissionDecision{pressure: reportHealthy, at: now.Add(reportObservationInterval)}
	require.NoError(t, budget.pace(ctx, 100))
	require.False(t, budget.nextWriteAt.IsZero())
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, budget.pace(cancelled, 100), context.Canceled)
}

func TestDailyReportValidationYieldsAndRecentDeadlineKeepsPressureReason(t *testing.T) {
	budget := dailyReportBudget{pressure: true, admission: func(context.Context) reportAdmissionDecision {
		return reportAdmissionDecision{pressure: reportPause, at: time.Now()}
	}}
	require.ErrorIs(t, budget.validationGate(t.Context()), model.ErrDailyReportResourcePressure)

	expired, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	require.ErrorIs(t, budget.gate(expired), model.ErrDailyReportResourcePressure)
	budget.pressure = false
	require.ErrorIs(t, budget.gate(expired), context.DeadlineExceeded)
}

func TestSharedAdmissionStopsAtWALPressure(t *testing.T) {
	db := setupBillingServiceTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.SystemInstance{}))
	now := time.Now()
	require.NoError(t, sharedReportAdmission.lock.Acquire(t.Context(), 1))
	sharedReportAdmission.db = model.DB
	sharedReportAdmission.decision = reportAdmissionDecision{at: now.Add(-reportObservationInterval)}
	sharedReportAdmission.lastQuiet = now
	sharedReportAdmission.quietAt = now.Add(-time.Minute)
	sharedReportAdmission.last = []model.DailyReportDatabaseLoad{{WALBytes: 1}}
	sharedReportAdmission.lock.Release(1)
	decision := checkReportAdmission(t.Context(), func(context.Context) ([]model.DailyReportDatabaseLoad, error) {
		return []model.DailyReportDatabaseLoad{{WALBytes: 1 + 32<<20}}, nil
	})
	assert.Equal(t, reportPause, decision.pressure)
	require.Len(t, decision.reasons, 1)
	assert.Regexp(t, `^source=main_db trigger=db_wal_rate sample=[0-9.]+B/s threshold=25165824B/s$`, decision.reasons[0])
}

func TestSharedAdmissionStopsForAnotherNodesLogFailure(t *testing.T) {
	db := setupBillingServiceTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.SystemInstance{}))
	now := time.Now().Truncate(time.Second)
	node := "foreground-peer"
	var before, after common.ReportForegroundSnapshot
	after.Operations[common.ReportForegroundLog] = common.ReportForegroundCounters{Completed: 100, Failed: 1}
	require.NoError(t, model.UpsertSystemInstance(node, map[string]any{"report_foreground": after},
		now.Add(-time.Minute).Unix(), now.Unix()))
	require.NoError(t, sharedReportAdmission.lock.Acquire(t.Context(), 1))
	sharedReportAdmission.db = model.DB
	sharedReportAdmission.lastQuiet = now
	sharedReportAdmission.quietAt = now.Add(-time.Minute)
	sharedReportAdmission.peerAt = time.Time{}
	sharedReportAdmission.peers = map[string]reportForegroundWindow{
		node: {at: now.Add(-5 * time.Second), snapshot: before},
	}
	sharedReportAdmission.decision = reportAdmissionDecision{at: now.Add(-2 * reportObservationInterval)}
	sharedReportAdmission.last = []model.DailyReportDatabaseLoad{{}}
	sharedReportAdmission.lock.Release(1)
	decision := checkReportAdmission(t.Context(), func(context.Context) ([]model.DailyReportDatabaseLoad, error) {
		return []model.DailyReportDatabaseLoad{{}}, nil
	})
	assert.Equal(t, reportPause, decision.pressure)
	assert.Contains(t, decision.reasons, "source=peer_foreground trigger=foreground_failure operation=log_write sample=1 threshold=1 completed=100")
}

func TestReportAdmissionKeepsCalibrationSeparateFromForegroundPressure(t *testing.T) {
	db := setupBillingServiceTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.SystemInstance{}))
	for _, calibrating := range []bool{true, false} {
		now := time.Now()
		prior := now.Add(-reportObservationInterval)
		require.NoError(t, sharedReportAdmission.lock.Acquire(t.Context(), 1))
		sharedReportAdmission.db = model.DB
		sharedReportAdmission.decision = reportAdmissionDecision{pressure: reportPause, at: prior, calibrating: calibrating}
		sharedReportAdmission.lastQuiet = now
		sharedReportAdmission.quietAt = now.Add(-time.Minute)
		sharedReportAdmission.last = []model.DailyReportDatabaseLoad{{}}
		sharedReportAdmission.local = reportForegroundWindow{at: prior, snapshot: common.CurrentReportForeground()}
		sharedReportAdmission.healthy = 0
		sharedReportAdmission.peerPressure = reportPressureObservation{}
		sharedReportAdmission.lock.Release(1)
		decision := checkReportAdmission(t.Context(), func(context.Context) ([]model.DailyReportDatabaseLoad, error) {
			return []model.DailyReportDatabaseLoad{{}}, nil
		})
		assert.Equal(t, reportPause, decision.pressure)
		assert.Equal(t, calibrating, decision.calibrating)
	}
}

func TestReportAdmissionRecoveryNeedsConsecutiveHealthySamples(t *testing.T) {
	db := setupBillingServiceTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.SystemInstance{}))
	now := time.Now()
	prior := now.Add(-reportObservationInterval)
	require.NoError(t, sharedReportAdmission.lock.Acquire(t.Context(), 1))
	sharedReportAdmission.db = model.DB
	sharedReportAdmission.decision = reportAdmissionDecision{pressure: reportPause, at: prior}
	sharedReportAdmission.local = reportForegroundWindow{at: prior, snapshot: common.CurrentReportForeground()}
	sharedReportAdmission.last = []model.DailyReportDatabaseLoad{{}}
	sharedReportAdmission.lastQuiet, sharedReportAdmission.quietAt = now, time.Time{}
	sharedReportAdmission.peerAt, sharedReportAdmission.peerPressure = now, reportPressureObservation{}
	sharedReportAdmission.healthy = 2
	sharedReportAdmission.lock.Release(1)

	decision := checkReportAdmission(t.Context(), func(context.Context) ([]model.DailyReportDatabaseLoad, error) {
		return []model.DailyReportDatabaseLoad{{Probe: 55 * time.Millisecond}}, nil
	})
	assert.Equal(t, reportPause, decision.pressure)
	assert.Contains(t, decision.reasons, "source=admission trigger=recovery_healthy_samples sample=0 threshold=3")
	assert.Contains(t, decision.reasons, "source=main_db trigger=db_probe_latency sample=55ms threshold=55ms")
}

func TestReportAdmissionDoesNotInheritStalePause(t *testing.T) {
	db := setupBillingServiceTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.SystemInstance{}))
	now := time.Now()
	stale := now.Add(-10 * time.Minute)
	require.NoError(t, sharedReportAdmission.lock.Acquire(t.Context(), 1))
	sharedReportAdmission.db = model.DB
	sharedReportAdmission.decision = reportAdmissionDecision{pressure: reportPause, at: stale}
	sharedReportAdmission.local = reportForegroundWindow{at: stale, snapshot: common.CurrentReportForeground()}
	sharedReportAdmission.last = []model.DailyReportDatabaseLoad{{}}
	sharedReportAdmission.lastQuiet, sharedReportAdmission.quietAt = now, time.Time{}
	sharedReportAdmission.peerAt, sharedReportAdmission.peerPressure = now, reportPressureObservation{}
	sharedReportAdmission.healthy = 0
	sharedReportAdmission.lock.Release(1)

	decision := checkReportAdmission(t.Context(), func(context.Context) ([]model.DailyReportDatabaseLoad, error) {
		return []model.DailyReportDatabaseLoad{{}}, nil
	})
	// The first sample after a gap may still reduce pace, but must not pause.
	assert.NotEqual(t, reportPause, decision.pressure, decision.reasons)
	assert.False(t, decision.recovering)
}

func TestDailyReportBudgetsShareOneWriteSchedule(t *testing.T) {
	lastReportBudget.Lock()
	lastReportBudget.db, lastReportBudget.nextWriteAt = model.DB, time.Time{}
	lastReportBudget.Unlock()
	build, check := &dailyReportBudget{}, &dailyReportBudget{}
	require.Zero(t, build.claimWrite(25, 25))
	assert.Positive(t, check.claimWrite(25, 25))
}
