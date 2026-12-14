package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDailyReportTargetedRepairDoesNotSuppressLateLogs(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	ctx := t.Context()
	today := start + 120*billingReportDaySeconds
	require.NoError(t, BuildBillingReportDay(ctx, start, "billing-test", "runner", nil, nil))
	var head billingReportHead
	require.NoError(t, db.Where("start = ?", start).Take(&head).Error)
	require.NoError(t, DiscoverLateBillingReportDays(ctx, today))
	require.NoError(t, db.Create(&billingReportRebuild{
		Start: start, RequestedAt: 1, RepairKind: DailyReportBilling, ExpectedGeneration: head.Generation,
	}).Error)
	require.NoError(t, db.Create(&Log{UserId: 7, CreatedAt: start + 1, Type: LogTypeConsume, Quota: 100}).Error)
	require.NoError(t, DiscoverLateBillingReportDays(ctx, today))
	approved, err := DailyReportScopes(ctx, start, today, today+4*3600, false)
	require.NoError(t, err)
	require.Equal(t, []DailyReportScope{{Start: start, Kind: DailyReportBilling}}, approved)
	revisions, err := DailyReportRebuildRevisions(ctx, approved)
	require.NoError(t, err)
	require.NoError(t, discardDailyReportRepair(db, start, revisions[start]))
	scopes, err := DailyReportScopes(ctx, start, today, today+4*3600, false)
	require.NoError(t, err)
	assert.ElementsMatch(t, []DailyReportScope{{Start: start, Kind: DailyReportBilling}, {Start: start, Kind: DailyReportUsage}}, scopes)
}

func TestDailyReportTargetedRepairDoesNotSuppressReceiptRebuild(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	ctx := t.Context()
	today := start + 120*billingReportDaySeconds
	date := time.Unix(start, 0).In(UsageAnalyticsZone()).Format(time.DateOnly)
	require.NoError(t, BuildUsageReportDay(ctx, date, "billing-test", "runner", nil))
	var head usageReportDay
	require.NoError(t, db.Where("start = ?", start).Take(&head).Error)
	require.NoError(t, db.Create(&billingReportRebuild{
		Start: start, RequestedAt: 1, RepairKind: DailyReportUsage, ExpectedGeneration: head.Generation,
	}).Error)
	require.NoError(t, queueUpstreamUsageRebuilds(db, map[int64]struct{}{start: {}}))
	scopes, err := DailyReportScopes(ctx, start, today, today+4*3600, false)
	require.NoError(t, err)
	assert.ElementsMatch(t, []DailyReportScope{{Start: start, Kind: DailyReportBilling}, {Start: start, Kind: DailyReportUsage}}, scopes)
}

func TestDailyReportTargetedRepairCannotPublishAfterHeadReplacement(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	ctx := t.Context()
	today := start + 120*billingReportDaySeconds
	const taskID, runner = "billing-test", "runner"
	require.NoError(t, db.Create(&Log{UserId: 7, CreatedAt: start + 1, Type: LogTypeConsume, Quota: 100}).Error)
	require.NoError(t, BuildBillingReportDay(ctx, start, taskID, runner, nil, nil))
	var earlier billingReportHead
	require.NoError(t, db.Where("start = ?", start).Take(&earlier).Error)
	require.NoError(t, BuildBillingReportDay(ctx, start, taskID, runner, nil, nil))
	var approved billingReportHead
	require.NoError(t, db.Where("start = ?", start).Take(&approved).Error)
	require.NotEqual(t, earlier.Generation, approved.Generation)
	require.NoError(t, db.Create(&billingReportRebuild{
		Start: start, RequestedAt: time.Now().UnixNano(), RepairKind: DailyReportBilling, ExpectedGeneration: approved.Generation,
	}).Error)
	scopes, err := DailyReportScopes(ctx, start, today, today+4*3600, false)
	require.NoError(t, err)
	revisions, err := DailyReportRebuildRevisions(ctx, scopes)
	require.NoError(t, err)
	require.NoError(t, BuildBillingReportDay(ctx, start, taskID, runner, nil, nil))
	var replacement billingReportHead
	require.NoError(t, db.Where("start = ?", start).Take(&replacement).Error)
	require.NoError(t, BuildBillingReportDay(WithDailyReportRebuildRevisions(StageDailyReport(ctx), revisions), start, taskID, runner, nil, nil))
	require.ErrorIs(t, PublishScheduledDailyReport(ctx, scopes, taskID, runner, start, revisions), errDailyReportSourceChanged)
	var current billingReportHead
	require.NoError(t, db.Where("start = ?", start).Take(&current).Error)
	assert.Equal(t, replacement.Generation, current.Generation)
}

func TestDailyReportTargetedRepairKeepsNewFullRequest(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	ctx := t.Context()
	const taskID, runner = "billing-test", "runner"
	require.NoError(t, db.Create(&Log{UserId: 7, CreatedAt: start + 1, Type: LogTypeConsume, Quota: 100}).Error)
	require.NoError(t, BuildBillingReportDay(ctx, start, taskID, runner, nil, nil))
	var approved billingReportHead
	require.NoError(t, db.Where("start = ?", start).Take(&approved).Error)
	require.NoError(t, db.Create(&billingReportRebuild{
		Start: start, RequestedAt: 1, RepairKind: DailyReportBilling, ExpectedGeneration: approved.Generation,
	}).Error)
	scopes := []DailyReportScope{{Start: start, Kind: DailyReportBilling}}
	revisions, err := DailyReportRebuildRevisions(ctx, scopes)
	require.NoError(t, err)
	require.NoError(t, BuildBillingReportDay(WithDailyReportRebuildRevisions(StageDailyReport(ctx), revisions), start, taskID, runner, nil, nil))
	require.NoError(t, queueUpstreamUsageRebuilds(db, map[int64]struct{}{start: {}}))
	require.ErrorIs(t, PublishScheduledDailyReport(ctx, scopes, taskID, runner, start, revisions), errDailyReportSourceChanged)
	var current billingReportHead
	require.NoError(t, db.Where("start = ?", start).Take(&current).Error)
	assert.Equal(t, approved.Generation, current.Generation)
	today := start + 120*billingReportDaySeconds
	scopes, err = DailyReportScopes(ctx, start, today, today+4*3600, false)
	require.NoError(t, err)
	assert.ElementsMatch(t, []DailyReportScope{{Start: start, Kind: DailyReportBilling}, {Start: start, Kind: DailyReportUsage}}, scopes)
}
