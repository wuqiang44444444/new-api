package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSharedReportSlotBlocksOverlapAndStopsNextBatchUnderPressure(t *testing.T) {
	db := setupVersionServiceTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.SystemTaskLock{}))
	ctx := t.Context()
	entered, release := make(chan struct{}), make(chan struct{})
	result := make(chan error, 1)
	admit := func(context.Context) error { return nil }
	go func() {
		result <- executeSharedReportBatch(ctx, admit, func(context.Context) error {
			close(entered)
			<-release
			return nil
		})
	}()
	select {
	case err := <-result:
		t.Fatalf("first background batch failed: %v", err)
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	err := executeSharedReportBatch(ctx, admit, func(context.Context) error { return assert.AnError })
	close(release)
	require.ErrorIs(t, err, errReportBatchDeferred)
	require.NoError(t, <-result)
	block := func(context.Context) error { return model.ErrDailyReportResourcePressure }
	require.ErrorIs(t, executeSharedReportBatch(ctx, block, func(context.Context) error { return assert.AnError }), errReportBatchDeferred)
	require.NoError(t, executeSharedReportBatch(ctx, admit, func(context.Context) error { return nil }))
}

func TestHistoricalCoverageSlotWithholdsWorkWhenAdmissionConsumesLease(t *testing.T) {
	db := setupVersionServiceTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.SystemTaskLock{}))
	const limit = 3 * time.Second
	gates := 0
	admit := func(context.Context) error {
		gates++
		if gates == 2 {
			// Represent time passing during the second admission check.
			reportExecutionSlot.expires = time.Now().Add(limit + time.Second)
		}
		return nil
	}
	unexpected := func(context.Context) error { return assert.AnError }
	require.ErrorIs(t, executeSharedReportBatchWithin(t.Context(), admit, limit, unexpected), errReportBatchDeferred)
	require.NoError(t, executeSharedReportBatchWithin(t.Context(), context.Context.Err, limit, func(ctx context.Context) error {
		deadline, ok := ctx.Deadline()
		require.True(t, ok)
		assert.Positive(t, time.Until(deadline))
		assert.LessOrEqual(t, time.Until(deadline), limit)
		assert.True(t, deadline.Add(reportBatchStopGrace).Before(reportExecutionSlot.expires))
		return nil
	}))
}

func TestHistoricalCoverageCancellationKeepsSharedSlotReserved(t *testing.T) {
	for _, stop := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(stop.Error(), func(t *testing.T) {
			db := setupVersionServiceTestDB(t)
			require.NoError(t, db.AutoMigrate(&model.SystemTaskLock{}))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			require.ErrorIs(t, executeSharedReportBatchWithin(ctx, context.Context.Err, 3*time.Second, func(batchCtx context.Context) error {
				if stop == context.Canceled {
					cancel()
					return batchCtx.Err()
				}
				return stop
			}), stop)
			require.ErrorIs(t, executeSharedReportBatch(t.Context(), context.Context.Err, func(context.Context) error {
				return assert.AnError
			}), errReportBatchDeferred)

			otherOwner := "coverage-takeover"
			acquired, err := model.RenewReportExecutionLease(t.Context(), otherOwner, reportExecutionSlot.drainingUntil, reportExecutionLeaseTTL)
			require.NoError(t, err)
			require.False(t, acquired)
			acquired, err = model.RenewReportExecutionLease(t.Context(), otherOwner, reportExecutionSlot.expires.Add(time.Second), reportExecutionLeaseTTL)
			require.NoError(t, err)
			require.True(t, acquired)
		})
	}
}

func TestComparisonDeferralLeavesOtherReportsRunnable(t *testing.T) {
	task := &model.SystemTask{Type: model.BillingComparisonTaskType, UpdatedAt: 1000, Result: `{"outcome":"deferred"}`}
	assert.True(t, comparisonCoolingDown(task, 1060))
	assert.False(t, comparisonCoolingDown(task, 1300))
	task.Type = model.UsageReportTaskType
	assert.False(t, comparisonCoolingDown(task, 1060))
	task.Type = model.BillingComparisonTaskType
	task.Result = `{"outcome":"failed"}`
	assert.True(t, comparisonCoolingDown(task, 1060))
	task.Result = `{"outcome":"saved"}`
	assert.False(t, comparisonCoolingDown(task, 1060))
}
