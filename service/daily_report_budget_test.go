package service

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDailyReportIsScheduledByDefaultForRelationalLogs(t *testing.T) {
	setupVersionServiceTestDB(t)
	main, logs := common.MainDatabaseType(), common.LogDatabaseType()
	t.Cleanup(func() { common.SetDatabaseTypes(main, logs) })
	common.SetDatabaseTypes(main, common.DatabaseTypeSQLite)
	require.True(t, (usageReportHandler{}).Enabled())
	common.SetDatabaseTypes(main, common.DatabaseTypeClickHouse)
	require.False(t, (usageReportHandler{}).Enabled())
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

func TestDailyReportCleanupDefersDuringCalibration(t *testing.T) {
	decision := reportAdmissionDecision{calibrating: true, pressure: reportPause, at: time.Now()}
	budget := dailyReportBudget{admission: func(context.Context) reportAdmissionDecision {
		current := decision
		decision = reportAdmissionDecision{pressure: reportHealthy, at: current.at.Add(reportObservationInterval)}
		return current
	}}
	ctx := context.WithValue(t.Context(), dailyReportCleanupWorkKey{}, true)
	require.ErrorIs(t, budget.pace(ctx, 25), model.ErrDailyReportResourcePressure)
}

func TestSharedAdmissionStopsAtWALPressure(t *testing.T) {
	db := setupVersionServiceTestDB(t)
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
	db := setupVersionServiceTestDB(t)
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
	db := setupVersionServiceTestDB(t)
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
	db := setupVersionServiceTestDB(t)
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

func dueReportCalibration(t *testing.T) func(time.Duration) reportAdmissionDecision {
	t.Helper()
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.SystemInstance{}))
	state := &sharedReportAdmission
	now := time.Now()
	require.NoError(t, state.lock.Acquire(t.Context(), 1))
	state.db = db
	state.lastQuiet = now.Add(-2 * reportBaselineInterval)
	state.quietAt = state.lastQuiet
	state.peerAt = now
	state.peers = nil
	state.peerPressure = reportPressureObservation{}
	state.last = []model.DailyReportDatabaseLoad{{}}
	state.local = reportForegroundWindow{at: now.Add(-time.Second), snapshot: common.CurrentReportForeground()}
	state.decision = reportAdmissionDecision{}
	state.lock.Release(1)
	return func(latency time.Duration) reportAdmissionDecision {
		require.NoError(t, state.lock.Acquire(t.Context(), 1))
		state.decision.at = time.Now().Add(-reportObservationInterval)
		state.lock.Release(1)
		return checkReportAdmission(t.Context(), func(context.Context) ([]model.DailyReportDatabaseLoad, error) {
			return []model.DailyReportDatabaseLoad{{Probe: latency}}, nil
		})
	}
}

func TestFinalCoverageDefersOnlyCalibration(t *testing.T) {
	db := setupDailyReportCoverageRetryDB(t)
	require.NoError(t, db.AutoMigrate(&model.TaskBillingDelivery{}, &model.SystemTask{}, &model.SystemTaskLock{}))
	prepareDailyReportExportTest(t)
	now := time.Now().In(model.UsageAnalyticsZone())
	day := time.Date(now.Year(), now.Month(), now.Day()-4, 0, 0, 0, 0, now.Location()).Unix()
	require.NoError(t, db.Create(&model.Log{UserId: 7, Type: model.LogTypeConsume, CreatedAt: day + 10, Quota: 40}).Error)
	ctx := model.WithLowPriorityDailyReport(t.Context())
	require.NoError(t, model.BuildBillingReportDay(model.StageDailyReport(ctx), day, "export-fixture", "runner", nil, nil))
	scopes := []model.DailyReportScope{{Start: day, Kind: model.DailyReportBilling}}
	var generations int64
	for _, busy := range []bool{true, false} {
		probe := dueReportCalibration(t)
		sampled := false
		work := model.WithDailyReportValidationGate(ctx, func(context.Context) error {
			sampled = true
			healthy := probe(0)
			require.False(t, healthy.calibrating)
			require.Equal(t, reportHealthy, healthy.pressure)
			if busy {
				pressure := probe(150 * time.Millisecond)
				require.Equal(t, reportPause, pressure.pressure)
				require.False(t, pressure.calibrating)
				return model.ErrDailyReportResourcePressure
			}
			return nil
		})
		err := model.PublishScheduledDailyReport(work, scopes, "export-fixture", "runner", day, nil)
		require.True(t, sampled)
		if busy {
			require.ErrorIs(t, err, model.ErrDailyReportResourcePressure)
		} else {
			require.NoError(t, err)
		}
		assert.True(t, probe(0).calibrating)
		require.NoError(t, db.Table("billing_report_generations").Count(&generations).Error)
		assert.EqualValues(t, 1, generations)
		var heads int64
		require.NoError(t, db.Table("billing_report_heads").Count(&heads).Error)
		assert.Equal(t, !busy, heads == 1)
	}
}

func TestReportAdmissionDefersCalibrationOnlyDuringSnapshot(t *testing.T) {
	setupVersionServiceTestDB(t)
	probe := dueReportCalibration(t)
	now := time.Now()
	work := model.WithDailyReportBatchExecutor(t.Context(), func(ctx context.Context, park bool, run func(context.Context) error) error {
		require.False(t, park)
		healthy := probe(0)
		require.Equal(t, reportHealthy, healthy.pressure)
		require.False(t, healthy.calibrating)
		busy := probe(150 * time.Millisecond)
		require.Equal(t, reportPause, busy.pressure)
		require.False(t, busy.calibrating)
		return model.ErrDailyReportResourcePressure
	})
	start := time.Date(now.Year(), now.Month(), now.Day()-4, 0, 0, 0, 0, model.UsageAnalyticsZone())
	partial, err := model.CompareBillingReportDay(work, start.Unix(), nil)
	require.ErrorIs(t, err, model.ErrDailyReportResourcePressure)
	require.Nil(t, partial)
	next := probe(0)
	assert.True(t, next.calibrating)
	assert.Equal(t, reportPause, next.pressure)
}

func TestDailyReportAdmissionAndBoundedReviewWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		samples := 0
		pressure := reportReduce
		b := &dailyReportBudget{admission: func(context.Context) reportAdmissionDecision {
			samples++
			return reportAdmissionDecision{at: time.Now(), pressure: pressure}
		}}
		require.NoError(t, b.admitComparison(ctx, 2, 8*time.Minute))
		require.Zero(t, samples)
		require.ErrorIs(t, b.admitComparison(ctx, 24598, 8*time.Minute), model.ErrDailyReportResourcePressure)
		require.Equal(t, 2, samples)
		pressure = reportHealthy
		require.NoError(t, b.admitComparison(ctx, 24598, 8*time.Minute))
		resumed := 0
		resume := func(context.Context) error { resumed++; return nil }
		for range 5 {
			require.NoError(t, b.waitForReview(ctx, resume))
		}
		require.Equal(t, 5, resumed)
		require.Equal(t, 5*reportObservationInterval, b.reviewWait)
		pressure = reportPause
		require.ErrorIs(t, b.waitForReview(ctx, resume), model.ErrDailyReportResourcePressure)
		require.Equal(t, 5*time.Minute, b.reviewWait)
		require.Equal(t, 5, resumed)
		pressure = reportHealthy
		require.ErrorIs(t, b.waitForReview(ctx, resume), model.ErrDailyReportResourcePressure)
	})
}
