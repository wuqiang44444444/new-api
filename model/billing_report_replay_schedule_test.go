package model

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLateLogExpandsPendingBillingUpgradeToBothReports(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	ctx := t.Context()
	today := start + 120*billingReportDaySeconds
	date := time.Unix(start, 0).In(UsageAnalyticsZone()).Format(time.DateOnly)
	period, err := ResolveUsageAnalyticsPeriod("day", date, time.Now().Unix())
	require.NoError(t, err)
	const taskID, runner = "billing-test", "runner"
	require.NoError(t, db.Create(&Log{UserId: 7, ModelName: "image", Type: LogTypeConsume,
		CreatedAt: start + 1, Quota: 100, RequestId: "original"}).Error)
	require.NoError(t, BuildBillingReportDay(ctx, start, taskID, runner, nil, nil))
	require.NoError(t, BuildUsageReportDay(ctx, date, taskID, runner, nil))
	require.NoError(t, db.Model(&billingReportGeneration{}).Where("start = ?", start).
		Update("detail_projection_version", 0).Error)
	require.NoError(t, DiscoverLateBillingReportDays(ctx, today))
	_, err = DiscoverCustomerOriginalReplayDays(ctx, today, today)
	require.NoError(t, err)
	originalScopes, err := DailyReportScopes(ctx, start, today, today, false)
	require.NoError(t, err)
	require.Equal(t, []DailyReportScope{{Start: start, Kind: DailyReportBilling}}, originalScopes)
	originalRevisions, err := DailyReportRebuildRevisions(ctx, originalScopes)
	require.NoError(t, err)
	require.Positive(t, originalRevisions[start].RequestedAt)

	require.NoError(t, db.Create(&Log{UserId: 7, ModelName: "image", Type: LogTypeConsume,
		CreatedAt: start + 2, Quota: 30, RequestId: "late-image", PromptTokens: 25, CompletionTokens: 10,
		Other: `{"request_path":"/v1/images/edits","billing_unit":"token","usage_semantic":"openai","completed_image_count":1,"image_token_usage":{"image_input":20,"image_output":10}}`,
	}).Error)
	require.NoError(t, DiscoverLateBillingReportDays(ctx, today))
	next, revision, due, usageOnly, err := NextDailyReportDay(ctx, today, today)
	require.NoError(t, err)
	require.True(t, due)
	require.Equal(t, start, next)
	scopes, err := DailyReportScopes(ctx, next, today, today, usageOnly)
	require.NoError(t, err)
	require.Equal(t, []DailyReportScope{{Start: start, Kind: DailyReportBilling}, {Start: start, Kind: DailyReportUsage}}, scopes)
	require.Greater(t, revision, originalRevisions[start].RequestedAt)
	revisions, err := DailyReportRebuildRevisions(ctx, scopes)
	require.NoError(t, err)
	require.Equal(t, revision, revisions[start].RequestedAt)

	staged, err := WithDailyReportLogBoundary(WithDailyReportRebuildRevisions(StageDailyReport(ctx), revisions))
	require.NoError(t, err)
	require.NoError(t, BuildBillingReportDay(staged, start, taskID, runner, nil, nil))
	require.NoError(t, BuildUsageReportDay(staged, date, taskID, runner, nil))
	require.NoError(t, PublishScheduledDailyReport(staged, scopes, taskID, runner, start, revisions))

	end := start + billingReportDaySeconds - 1
	pinned, manifest, err := ResolveBillingReport(ctx, start, end, "")
	require.NoError(t, err)
	require.Equal(t, 1, manifest.PublishedDays)
	statement, err := GetBillingCustomerStatement(pinned, 7, start, end, "api_key", 0, "", "")
	require.NoError(t, err)
	usage, _, err := GetPublishedUsageCustomer(ctx, period, 7, "")
	require.NoError(t, err)
	assert.EqualValues(t, 130, statement.Summary.NetQuota)
	assert.Equal(t, statement.Summary.NetQuota, usage.Total.NetQuota)
	assert.EqualValues(t, 2, usage.Total.TotalCalls)
	assert.EqualValues(t, 20, usage.Total.TokenDetails["image_input"])
	assert.EqualValues(t, 10, usage.Total.TokenDetails["image_output"])
	require.NotNil(t, usage.Total.ActualImageCount)
	assert.EqualValues(t, 1, *usage.Total.ActualImageCount)

	require.NoError(t, DiscoverLateBillingReportDays(ctx, today))
	var pending int64
	require.NoError(t, db.Model(&billingReportRebuild{}).Where("start = ?", start).Count(&pending).Error)
	assert.Zero(t, pending)
}

func TestLateLogsQueuePreviouslyUnpublishedDayOutsideLookback(t *testing.T) {
	db, day, _ := setupBillingReportTest(t)
	ctx := t.Context()
	today := day + 120*billingReportDaySeconds
	require.NoError(t, db.Create(&[]billingReportSourceCursor{
		{ID: 1, UpperLogID: 3000},
		{ID: billingReportReplayCursorID, OriginalReplayVersion: CustomerOriginalReplayVersion,
			DetailProjectionVersion: CustomerBillingDetailProjectionVersion},
	}).Error)
	require.NoError(t, db.Create(&[]Log{
		{Id: 1, CreatedAt: day - 1, Type: LogTypeConsume},
		{Id: 3001, CreatedAt: day + 1, Type: LogTypeConsume},
		{Id: 3002, CreatedAt: today - 2*billingReportDaySeconds, Type: LogTypeConsume},
	}).Error)

	require.NoError(t, DiscoverLateBillingReportDays(ctx, today))
	var queued []billingReportRebuild
	require.NoError(t, db.Find(&queued).Error)
	require.Len(t, queued, 1)
	assert.Equal(t, day, queued[0].Start)

	next, _, due, usageOnly, err := NextDailyReportDay(ctx, today, today)
	require.NoError(t, err)
	require.True(t, due)
	require.Equal(t, day, next)
	scopes, err := DailyReportScopes(ctx, next, today, today, usageOnly)
	require.NoError(t, err)
	assert.Equal(t, []DailyReportScope{{Start: day, Kind: DailyReportBilling}, {Start: day, Kind: DailyReportUsage}}, scopes)
}

func TestCustomerOriginalReplayDiscoverySchedulesOldDatesAutomatically(t *testing.T) {
	db, today, _ := setupBillingReportTest(t)
	ctx := context.Background()
	old := today - 120*billingReportDaySeconds
	missing := old - 4*billingReportDaySeconds
	current := today - 2*billingReportDaySeconds
	require.NoError(t, db.Create(&[]Log{
		{UserId: 7, Type: LogTypeConsume, CreatedAt: old + 1},
		{UserId: 7, Type: LogTypeRefund, CreatedAt: missing + 1},
		{UserId: 7, Type: LogTypeConsume, CreatedAt: current + 1},
	}).Error)
	require.NoError(t, db.Create(&[]billingReportGeneration{
		{ID: "old", Start: old, Published: true, OriginalReplayVersion: CustomerOriginalReplayVersion},
		{ID: "current", Start: current, Published: true, OriginalReplayVersion: CustomerOriginalReplayVersion, DetailProjectionVersion: CustomerBillingDetailProjectionVersion},
	}).Error)
	require.NoError(t, db.Create(&billingReportSourceCursor{
		ID: billingReportReplayCursorID, OriginalReplayVersion: CustomerOriginalReplayVersion,
	}).Error)
	require.NoError(t, db.Create(&[]billingReportHead{
		{Start: old, Generation: "old"},
		{Start: current, Generation: "current"},
	}).Error)
	require.NoError(t, db.Create(&usageReportDay{Start: current, Generation: "current-usage", MeterVersion: usageReportMeterVersion}).Error)
	more, err := DiscoverCustomerOriginalReplayDays(ctx, today, today)
	require.NoError(t, err)
	assert.True(t, more)
	var queued billingReportRebuild
	require.NoError(t, db.Take(&queued).Error)
	assert.Equal(t, old, queued.Start)
	assert.Equal(t, CustomerOriginalReplayVersion, queued.OriginalReplayVersion)

	// Discovery resumes only after the worker consumes the first queue item.
	more, err = DiscoverCustomerOriginalReplayDays(ctx, today, today)
	require.NoError(t, err)
	assert.True(t, more)
	var count int64
	require.NoError(t, db.Model(&billingReportRebuild{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	require.NoError(t, db.Delete(&queued).Error)

	more, err = DiscoverCustomerOriginalReplayDays(ctx, today, today)
	require.NoError(t, err)
	assert.True(t, more)
	var older billingReportRebuild
	require.NoError(t, db.Where("start = ?", missing).Take(&older).Error)
	require.NoError(t, db.Delete(&older).Error)
	for range 2 {
		more, err = DiscoverCustomerOriginalReplayDays(ctx, today, today)
		require.NoError(t, err)
		assert.False(t, more)
	}
	require.NoError(t, db.Model(&billingReportRebuild{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestDailyReportSelectsYesterdayBeforeAutomaticOriginalReplay(t *testing.T) {
	db, today, _ := setupBillingReportTest(t)
	ctx := context.Background()
	yesterday := today - billingReportDaySeconds
	old := today - 120*billingReportDaySeconds
	now := today + 4*3600
	require.NoError(t, db.Create(&Log{UserId: 7, Type: LogTypeConsume, CreatedAt: old + 1}).Error)
	require.NoError(t, db.Create(&billingReportRebuild{Start: today, RequestedAt: 1}).Error)
	_, err := DiscoverCustomerOriginalReplayDays(ctx, today, now)
	require.NoError(t, err)

	next, _, due, _, err := NextDailyReportDay(ctx, today, now)
	require.NoError(t, err)
	require.True(t, due)
	assert.Equal(t, yesterday, next)
	require.NoError(t, db.Create(&usageReportDay{Start: yesterday, AsOf: now}).Error)
	require.NoError(t, db.Create(&billingReportHead{Start: yesterday, AsOf: now}).Error)

	// An open day with out-of-date heads and an explicit request still waits
	// for its normal close window. Its request also does not block discovery.
	require.NoError(t, db.Create(&usageReportDay{Start: today, Generation: "open-usage", AsOf: now}).Error)
	require.NoError(t, db.Create(&billingReportGeneration{ID: "open-billing", Start: today, Published: true, AsOf: now}).Error)
	require.NoError(t, db.Create(&billingReportHead{Start: today, Generation: "open-billing", AsOf: now}).Error)

	next, revision, due, _, err := NextDailyReportDay(ctx, today, now)
	require.NoError(t, err)
	require.True(t, due)
	assert.Equal(t, old, next)
	assert.Positive(t, revision)
}

func TestDailyReportSchedulesRestoredHistoricalBoundaryBelowAppendCursor(t *testing.T) {
	db, today, _ := setupBillingReportTest(t)
	start := today - 120*billingReportDaySeconds
	ctx := t.Context()
	require.NoError(t, db.Create(&billingReportGeneration{
		ID: "copied-bill", Start: start, Rows: 2, UpperLogID: 20, Published: true,
		OriginalReplayVersion: CustomerOriginalReplayVersion, DetailProjectionVersion: CustomerBillingDetailProjectionVersion,
		HistoricalSource: dailyReportSourceDetails,
	}).Error)
	require.NoError(t, db.Create(&billingReportHead{Start: start, Generation: "copied-bill"}).Error)
	require.NoError(t, db.Create(&usageReportDay{Start: start, Generation: "current-usage", MeterVersion: usageReportMeterVersion,
		AsOf: start + 2*billingReportDaySeconds}).Error)
	require.NoError(t, db.Create(&[]billingReportSourceCursor{
		{ID: 1, UpperLogID: 1000},
		{ID: billingReportReplayCursorID, OriginalReplayVersion: CustomerOriginalReplayVersion,
			DetailProjectionVersion: CustomerBillingDetailProjectionVersion},
	}).Error)
	logs := []Log{
		{Id: 19, CreatedAt: start + 1, Type: LogTypeConsume},
		{Id: 20, CreatedAt: start + 2, Type: LogTypeConsume},
	}
	require.NoError(t, db.Create(&logs[0]).Error)
	_, err := DiscoverCustomerOriginalReplayDays(ctx, today, today)
	require.NoError(t, err)
	_, err = DiscoverCustomerOriginalReplayDays(ctx, today, today)
	require.NoError(t, err)
	var rows int64
	require.NoError(t, db.Model(&billingReportRebuild{}).Where("start = ?", start).Count(&rows).Error)
	assert.EqualValues(t, 1, rows)
	var queued billingReportRebuild
	require.NoError(t, db.Where("start=?", start).Take(&queued).Error)
	assert.True(t, queued.SourceCheck)
	require.NoError(t, db.Create(&logs[1]).Error)
	now := today + int64(dailyReportCoverageRetryDelay.Seconds())
	_, err = DiscoverCustomerOriginalReplayDays(ctx, today, now)
	require.NoError(t, err)
	require.NoError(t, db.Model(&billingReportRebuild{}).Where("start = ?", start).Count(&rows).Error)
	assert.EqualValues(t, 1, rows)
	scopes, err := DailyReportScopes(ctx, start, today, now, false)
	require.NoError(t, err)
	assert.Equal(t, []DailyReportScope{{Start: start, Kind: DailyReportBilling}, {Start: start, Kind: DailyReportUsage}}, scopes)
}

func TestLateSourceOverlapResumesWithoutIDAdvance(t *testing.T) {
	db, day, _ := setupBillingReportTest(t)
	ctx := t.Context()
	today := day + 120*86400
	require.NoError(t, db.Create(&Log{Id: 2000, CreatedAt: today + 1, Type: LogTypeConsume}).Error)
	require.NoError(t, DiscoverLateBillingReportDays(ctx, today))
	require.NoError(t, DiscoverLateBillingReportDays(ctx, today))
	require.NoError(t, db.Create(&Log{Id: 1999, CreatedAt: day + 1, Type: LogTypeConsume}).Error)
	require.NoError(t, DiscoverLateBillingReportDays(ctx, today))
	var queued []billingReportRebuild
	require.NoError(t, db.Find(&queued).Error)
	require.Empty(t, queued)
	require.NoError(t, db.Model(&billingReportSourceCursor{}).Where("id=?", 1).Update("last_overlap_at", time.Now().Unix()-300).Error)
	require.NoError(t, DiscoverLateBillingReportDays(ctx, today))
	require.NoError(t, db.Find(&queued).Error)
	require.Len(t, queued, 1)
	assert.Equal(t, day, queued[0].Start)
	require.NoError(t, db.Create(&Log{Id: 1998, CreatedAt: day - 1, Type: LogTypeConsume}).Error)
	require.NoError(t, DiscoverLateBillingReportDays(ctx, today+86400))
	require.NoError(t, db.Find(&queued).Error)
	require.Len(t, queued, 2)
}
