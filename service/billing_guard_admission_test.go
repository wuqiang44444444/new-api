//go:build reportbench && !yuan_gateway_local_dev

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

func TestBillingGuardReadRechecksCalibrationOutsideSlot(t *testing.T) {
	db := setupVersionServiceTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.SystemTaskLock{}))
	ctx := model.BenchmarkBillingGuardRead(t.Context(), 256)
	for _, tc := range []struct {
		name              string
		park, calibrating bool
	}{
		{"between guard pages", true, true},
		{"live pressure", true, false},
		{"snapshot cannot park", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var admissions, reads int
			b := dailyReportBudget{admission: func(context.Context) reportAdmissionDecision {
				admissions++
				if admissions == 1 {
					return reportAdmissionDecision{pressure: reportPause, calibrating: tc.calibrating}
				}
				if admissions == 2 {
					require.True(t, reportExecutionSlot.TryLock(), "must release the execution slot while waiting")
					reportExecutionSlot.Unlock()
				}
				return reportAdmissionDecision{pressure: reportHealthy}
			}}
			err := b.execute(ctx, tc.park, func(context.Context) error {
				reads++
				return nil
			})
			if tc.park && tc.calibrating {
				require.NoError(t, err)
				assert.Equal(t, 1, reads)
			} else {
				require.ErrorIs(t, err, model.ErrDailyReportResourcePressure)
				assert.Zero(t, reads)
			}
		})
	}
}

// Pace a non-parkable source/detail pair with an online write always active.
// The delay alone must not exhaust the snapshot before a peak day can finish.
func TestPeakComparisonAllowsProgressDuringContinuousWrites(t *testing.T) {
	db := setupVersionServiceTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.SystemTaskLock{}))
	synctest.Test(t, func(t *testing.T) {
		const rows = 1574210
		const pages = 2 * ((rows + 127) / 128)
		// Supply the combined page estimate through the benchmark read context.
		ctx := model.BenchmarkBillingGuardRead(t.Context(), pages*128)
		foreground := common.BeginReportForeground(common.ReportForegroundSettlement)
		defer foreground.Finish(false)
		b := dailyReportBudget{admission: func(context.Context) reportAdmissionDecision {
			return reportAdmissionDecision{at: time.Now(), pressure: reportHealthy}
		}}
		run := func(context.Context) error { return nil }
		require.NoError(t, b.execute(ctx, false, run))
		started := time.Now()
		require.NoError(t, b.execute(ctx, false, run))
		spacing := time.Since(started)
		assert.Positive(t, spacing)
		assert.Less(t, spacing*pages, 8*time.Minute)
	})
}
