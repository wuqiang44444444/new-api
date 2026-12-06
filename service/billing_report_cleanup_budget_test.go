package service

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestBillingCleanupAllowsSteadyRequestsAndYieldsToBurstBeforeNextSample(t *testing.T) {
	now := time.Now()
	observed := common.CurrentReportForeground().Operations[common.ReportForegroundRequest].Completed
	b := dailyReportBudget{
		admission: func(context.Context) reportAdmissionDecision {
			return reportAdmissionDecision{at: now, idle: true, localCompleted: observed}
		}}
	ctx := context.WithValue(t.Context(), dailyReportCleanupWorkKey{}, true)
	ctx = context.WithValue(ctx, billingReportCleanupWorkKey{}, true)
	require.NoError(t, b.validationGate(ctx))
	first := common.BeginReportForeground(common.ReportForegroundRequest)
	require.NoError(t, b.validationGate(ctx))
	first.Finish(false)
	require.NoError(t, b.validationGate(ctx))
	burst := make([]common.ReportForegroundSample, 24)
	for i := range burst {
		burst[i] = common.BeginReportForeground(common.ReportForegroundRequest)
	}
	err := b.validationGate(ctx)
	for _, fg := range burst {
		fg.Finish(false)
	}
	require.ErrorIs(t, err, model.ErrDailyReportResourcePressure)
	observed = common.CurrentReportForeground().Operations[common.ReportForegroundRequest].Completed
	now = now.Add(time.Second)
	require.NoError(t, b.validationGate(ctx))
}

func TestBillingCleanupDetectsCompletedBurstBetweenSamples(t *testing.T) {
	now := time.Now()
	base := common.CurrentReportForeground()
	sample := reportAdmissionDecision{at: now.Add(-time.Second / 4), localArrivalRate: 2, localActive: base.Active, localCompleted: base.Operations[common.ReportForegroundRequest].Completed}
	b := dailyReportBudget{admission: func(context.Context) reportAdmissionDecision { return sample }}
	ctx := context.WithValue(t.Context(), dailyReportCleanupWorkKey{}, true)
	ctx = context.WithValue(ctx, billingReportCleanupWorkKey{}, true)
	for i := 0; i < 22; i++ {
		common.BeginReportForeground(common.ReportForegroundRequest).Finish(false)
	}
	require.ErrorIs(t, b.validationGate(ctx), model.ErrDailyReportResourcePressure)
	w := reportForegroundWindow{at: now.Add(-time.Second), snapshot: base, arrivalRate: 2}
	w.observe(now, common.CurrentReportForeground(), false)
	require.True(t, w.cleanupBurst)
	sample.at, sample.cleanupBurst, sample.localCompleted = now, true, common.CurrentReportForeground().Operations[common.ReportForegroundRequest].Completed
	require.ErrorIs(t, b.validationGate(ctx), model.ErrDailyReportResourcePressure)
}

func TestBillingCleanupPacesOnlyWhenBusyOrReduced(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.WithValue(t.Context(), dailyReportCleanupWorkKey{}, true)
		ctx = context.WithValue(ctx, billingReportCleanupWorkKey{}, true)
		d := reportAdmissionDecision{idle: true, localCompleted: common.CurrentReportForeground().Operations[common.ReportForegroundRequest].Completed}
		b := dailyReportBudget{admission: func(context.Context) reportAdmissionDecision { d.at = time.Now(); return d }}
		start := time.Now()
		require.NoError(t, b.pace(ctx, 2000))
		require.NoError(t, b.pace(ctx, 2000))
		require.Equal(t, start, time.Now(), "consecutive idle batches need no quota wait")
		request := common.BeginReportForeground(common.ReportForegroundRequest)
		err := b.pace(ctx, 2000)
		request.Finish(false)
		require.NoError(t, err)
		require.Equal(t, start.Add(time.Second), time.Now(), "live traffic must pay the previous full batch")
		d.localCompleted = common.CurrentReportForeground().Operations[common.ReportForegroundRequest].Completed
		d.pressure = reportReduce
		require.NoError(t, b.pace(ctx, 2000))
		require.Equal(t, start.Add(2*time.Second), time.Now(), "mild database pressure caps even idle cleanup")
		d.pressure = reportPause
		require.ErrorIs(t, b.pace(ctx, 2000), model.ErrDailyReportResourcePressure)
		require.Equal(t, start.Add(2*time.Second), time.Now(), "severe pressure stops the next batch immediately")
		d.pressure = reportHealthy
		require.NoError(t, b.pace(ctx, 2000))
		require.Equal(t, start.Add(2*time.Second), time.Now(), "healthy idle work resumes without ramping")
	})
}
