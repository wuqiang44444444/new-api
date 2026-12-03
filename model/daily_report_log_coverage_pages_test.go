package model

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPostgresDailyReportCoveragePagesKeepOneSnapshot(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	if db.Dialector.Name() != "postgres" {
		t.Skip("PostgreSQL log coverage pages")
	}
	t.Setenv("SQL_DSN", os.Getenv("TEST_BILLING_REPORT_DSN"))
	ctx, closeSource, err := OpenUsageReportSource(t.Context())
	require.NoError(t, err)
	t.Cleanup(closeSource)
	sample, err := DailyReportDatabaseSampler(ctx)
	require.NoError(t, err)
	ctx = WithDailyReportValidationGate(ctx, func(ctx context.Context) error {
		_, err := sample(ctx)
		return err
	})
	// The keyset must advance on id even when all records have the same timestamp.
	require.NoError(t, db.Exec(`
		INSERT INTO logs (id, created_at, type, quota)
		SELECT n, ?, CAST(CASE n % 3 WHEN 0 THEN ? WHEN 1 THEN ? ELSE ? END AS bigint), 100
		FROM generate_series(1, ?) AS n
	`, start, LogTypeConsume, LogTypeRefund, LogTypeError, dailyReportCoveragePageRows+3).Error)
	require.NoError(t, db.Exec("INSERT INTO logs (id, created_at, type) VALUES (?, ?, ?), (?, ?, ?)",
		dailyReportCoveragePageRows+4, start-1, LogTypeConsume,
		dailyReportCoveragePageRows+5, start+billingReportDaySeconds, LogTypeConsume).Error)
	window := dailyReportLogWindow{start: start, upper: dailyReportCoveragePageRows + 1}
	bounds := dailyReportLogBounds{billingPrevious: dailyReportCoveragePageRows + 3, usagePrevious: 17, includeBilling: true, includeUsage: true}
	want, err := readPostgresDailyReportCoverageStatement(ctx, window, bounds, dailyReportCoverageTimeout)
	require.NoError(t, err)
	require.Equal(t, int64(dailyReportCoveragePageRows+1), want.UsageRows)
	require.EqualValues(t, 17, want.UsagePreviousRows)
	require.Greater(t, want.BillingPreviousRows, want.BillingRows)

	var pages []bool
	probe := WithDailyReportBatchExecutor(ctx, func(ctx context.Context, allowPark bool, read func(context.Context) error) error {
		pages = append(pages, allowPark)
		if err := read(ctx); err != nil {
			return err
		}
		if len(pages) == 1 {
			// The change is committed before the second page reads this row.
			require.NoError(t, db.Exec("UPDATE logs SET quota = 200 WHERE id = ?", window.upper).Error)
		}
		return nil
	})
	got, err := readPostgresDailyReportCoveragePages(probe, window, bounds)
	require.NoError(t, err)
	assert.Equal(t, []bool{true, false}, pages)
	assert.Equal(t, want, got)

	stopped := 0
	interrupted := WithDailyReportBatchExecutor(ctx, func(ctx context.Context, _ bool, read func(context.Context) error) error {
		stopped++
		if stopped == 2 {
			expired, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
			defer cancel()
			return read(expired)
		}
		return read(ctx)
	})
	got, err = readPostgresDailyReportCoveragePages(interrupted, window, bounds)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Empty(t, got, "a partial snapshot must not be usable for publication")

	fresh, err := readPostgresDailyReportCoveragePages(ctx, window, bounds)
	require.NoError(t, err)
	assert.Equal(t, want.UsageRows, fresh.UsageRows)
	assert.NotEqual(t, want.UsageRevision, fresh.UsageRevision)
	want, err = readPostgresDailyReportCoverageStatement(ctx, window, bounds, dailyReportCoverageTimeout)
	require.NoError(t, err)
	assert.Equal(t, want, fresh)
}
