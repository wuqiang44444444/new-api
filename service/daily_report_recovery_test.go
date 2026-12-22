package service

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDailyReportWaitsForRecoveryOnlyOncePerPass(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		budget := dailyReportBudget{admission: func(context.Context) reportAdmissionDecision {
			return reportAdmissionDecision{pressure: reportPause, recovering: true, at: time.Now()}
		}}
		ctx := t.Context()
		start := time.Now()

		require.ErrorIs(t, budget.gate(ctx), model.ErrDailyReportResourcePressure)
		assert.Equal(t, 10*time.Second, time.Since(start))
		require.ErrorIs(t, budget.gate(ctx), model.ErrDailyReportResourcePressure)
		assert.Equal(t, 10*time.Second, time.Since(start))
	})
}

func TestDailyReportRecoveryDeadlineBoundsSamplingAndCalibration(t *testing.T) {
	for _, phase := range []string{"sampling", "calibration"} {
		t.Run(phase, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
				defer cancel()
				start := time.Now()
				sampled := false
				budget := dailyReportBudget{admission: func(ctx context.Context) reportAdmissionDecision {
					now := time.Now()
					if !sampled {
						sampled = true
						return reportAdmissionDecision{pressure: reportPause, recovering: true, at: now}
					}
					if phase == "sampling" {
						<-ctx.Done()
						return reportAdmissionDecision{pressure: reportHealthy, at: now}
					}
					assert.Less(t, now.Sub(start), 10*time.Second, "no sample should start at or after the deadline")
					return reportAdmissionDecision{pressure: reportPause, calibrating: true, at: now}
				}}

				require.ErrorIs(t, budget.gate(ctx), model.ErrDailyReportResourcePressure)
				assert.Equal(t, 10*time.Second, time.Since(start))
				require.NoError(t, ctx.Err(), "the recovery deadline must be independent of the parent")
			})
		})
	}
}
