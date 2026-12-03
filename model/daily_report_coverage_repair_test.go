package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLegacyUsageCoverageRepairActivatesOldFailuresOnce(t *testing.T) {
	db, today, _ := setupBillingReportTest(t)
	ctx := t.Context()
	now := time.Unix(today+dailyReportCloseDelay+60, 0)
	future := now.Add(time.Hour).Unix()
	newerDay, olderDay := today-2*billingReportDaySeconds, today-3*billingReportDaySeconds
	currentDay, retryTimeoutDay := today-4*billingReportDaySeconds, today-5*billingReportDaySeconds
	rejectedAgainDay := today - 6*billingReportDaySeconds
	yesterday := today - billingReportDaySeconds
	require.NoError(t, db.Create(&usageReportDay{Start: yesterday, MeterVersion: 14, Generation: "yesterday-usage", AsOf: now.Unix()}).Error)
	require.NoError(t, db.Create(&billingReportHead{Start: yesterday, Generation: "yesterday-billing", AsOf: now.Unix()}).Error)
	for day, meter := range map[int64]int{newerDay: 10, olderDay: 10, currentDay: 14, retryTimeoutDay: 10, rejectedAgainDay: 10} {
		require.NoError(t, db.Create(&usageReportDay{Start: day, MeterVersion: meter, Generation: "published"}).Error)
	}
	for _, row := range []dailyReportRetry{
		{Start: newerDay, Kind: DailyReportUsage, ReleaseVersion: 14, RetryAt: future, CoverageIssue: true, FailureReason: "coverage"},
		{Start: olderDay, Kind: DailyReportUsage, ReleaseVersion: 14, RetryAt: future, CoverageIssue: true, FailureReason: "coverage"},
		{Start: currentDay, Kind: DailyReportUsage, ReleaseVersion: 14, RetryAt: future, CoverageIssue: true, FailureReason: "coverage"},
		{Start: retryTimeoutDay, Kind: DailyReportUsage, ReleaseVersion: 14, RetryAt: future, FailureReason: "timeout"},
		{Start: newerDay, Kind: DailyReportBilling, ReleaseVersion: billingReportReleaseVersion, RetryAt: future, CoverageIssue: true, FailureReason: "coverage"},
	} {
		require.NoError(t, db.Create(&row).Error)
	}
	require.NoError(t, DeferDailyReportDate(ctx, rejectedAgainDay, DailyReportUsage, errDailyReportCoverageDecreased))
	var before dailyReportRetry
	require.NoError(t, db.Where("start = ? AND kind = ?", rejectedAgainDay, DailyReportUsage).Take(&before).Error)

	ready, err := ResumeLegacyUsageCoverageRetries(ctx, now, "billing-test", "runner")
	require.NoError(t, err)
	require.True(t, ready)
	for _, day := range []int64{newerDay, olderDay} {
		var row dailyReportRetry
		require.NoError(t, db.Where("start = ? AND kind = ?", day, DailyReportUsage).Take(&row).Error)
		assert.Equal(t, now.Unix(), row.RetryAt)
		assert.True(t, row.CoverageIssue)
	}
	for _, expected := range []struct {
		day   int64
		kind  string
		retry int64
	}{
		{currentDay, DailyReportUsage, future}, {retryTimeoutDay, DailyReportUsage, future},
		{newerDay, DailyReportBilling, future}, {rejectedAgainDay, DailyReportUsage, before.RetryAt},
	} {
		var row dailyReportRetry
		require.NoError(t, db.Where("start = ? AND kind = ?", expected.day, expected.kind).Take(&row).Error)
		assert.Equal(t, expected.retry, row.RetryAt)
	}
	// A companion retry still controls the date's eligibility.
	start, _, due, _, err := NextDailyReportDay(ctx, today, now.Unix())
	require.NoError(t, err)
	require.True(t, due)
	assert.Equal(t, olderDay, start)
	require.NoError(t, db.Model(&dailyReportRetry{}).Where("start = ? AND kind = ?", newerDay, DailyReportBilling).
		Update("retry_at", now.Unix()).Error)
	start, _, due, _, err = NextDailyReportDay(ctx, today, now.Unix())
	require.NoError(t, err)
	require.True(t, due)
	assert.Equal(t, newerDay, start)
	require.NoError(t, db.Model(&dailyReportRetry{}).Where("start = ? AND kind = ?", newerDay, DailyReportBilling).
		Update("retry_at", future).Error)
	require.NoError(t, DeferDailyReportDate(ctx, olderDay, DailyReportUsage, errDailyReportCoverageDecreased))
	var retry dailyReportRetry
	require.NoError(t, db.Where("start = ? AND kind = ?", olderDay, DailyReportUsage).Take(&retry).Error)
	ready, err = ResumeLegacyUsageCoverageRetries(ctx, now, "billing-test", "runner")
	require.NoError(t, err)
	assert.False(t, ready)
	var after dailyReportRetry
	require.NoError(t, db.Where("start = ? AND kind = ?", olderDay, DailyReportUsage).Take(&after).Error)
	assert.Equal(t, retry.RetryAt, after.RetryAt)
}
