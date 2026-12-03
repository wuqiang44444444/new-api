package model

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHistoricalImageReportReviewQueuesOnlyApprovedChangedProjection(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	ctx := t.Context()
	day := time.Unix(start, 0).In(UsageAnalyticsZone())
	const taskID, runner = "billing-test", "runner"
	freeze := func(log *Log, row *CustomerExportRow) {
		var other map[string]any
		require.NoError(t, common.UnmarshalJsonStr(log.Other, &other))
		row.FreezeStatementInputTokens(other, int64(log.PromptTokens))
	}
	const evidence = `{"request_path":"/v1/images/edits","usage_semantic":"openai","image":true,"image_ratio":1,"image_output":300,"group_ratio":1,"contract_applicable":false,"model_ratio":1,"admin_info":{"usage_billing_path":"upstream"}}`
	log := Log{UserId: 7, TokenId: 11, ChannelId: 21, ModelName: "image", Type: LogTypeConsume, RequestId: "image-edit",
		CreatedAt: start + 10, Quota: 100, PromptTokens: 800, CompletionTokens: 30,
		Other: strings.Replace(evidence, `"image_ratio":1,`, "", 1)}
	require.NoError(t, db.Create(&log).Error)
	require.NoError(t, BuildBillingReportDay(ctx, start, taskID, runner, nil, freeze))
	require.NoError(t, BuildUsageReportDay(ctx, day.Format(time.DateOnly), taskID, runner, nil))

	// Simulate a current v14 snapshot whose historical input was not recognized.
	require.NoError(t, db.Model(&log).Update("other", evidence).Error)
	review, err := InspectHistoricalImageReports(ctx, day)
	require.NoError(t, err)
	require.Equal(t, "different", review.Usage.Status)
	require.Equal(t, "different", review.Billing.Status)
	require.NotEmpty(t, review.Billing.Generation)
	var pending int64
	require.NoError(t, db.Model(&billingReportRebuild{}).Count(&pending).Error)
	require.Zero(t, pending, "inspection performs no queue writes")
	require.Error(t, RequestHistoricalImageReportRepair(ctx, review.Date, DailyReportUsage, strings.Repeat("0", 32)))
	require.NoError(t, RequestHistoricalImageReportRepair(ctx, review.Date, DailyReportUsage, review.Usage.Generation))
	require.NoError(t, RequestHistoricalImageReportRepair(ctx, review.Date, DailyReportUsage, review.Usage.Generation))

	today := day.AddDate(0, 0, 2).Unix()
	scopes, err := DailyReportScopes(ctx, start, today, today+4*3600, false)
	require.NoError(t, err)
	require.Equal(t, []DailyReportScope{{Start: start, Kind: DailyReportUsage}}, scopes)
	revisions, err := DailyReportRebuildRevisions(ctx, scopes)
	require.NoError(t, err)
	require.NoError(t, BuildUsageReportDay(StageDailyReport(ctx), review.Date, taskID, runner, nil))
	require.NoError(t, PublishScheduledDailyReport(ctx, scopes, taskID, runner, start, revisions))

	current, err := InspectHistoricalImageReports(ctx, day)
	require.NoError(t, err)
	assert.Equal(t, "equivalent", current.Usage.Status)
	assert.NotEqual(t, review.Usage.Generation, current.Usage.Generation)
	assert.Equal(t, review.Billing.Generation, current.Billing.Generation)
	period, err := ResolveUsageAnalyticsPeriod(UsageAnalyticsPeriodDay, review.Date, today+4*3600)
	require.NoError(t, err)
	published, _, err := GetPublishedUsageCustomer(ctx, period, log.UserId, "")
	require.NoError(t, err)
	assert.EqualValues(t, 300, published.Total.TokenDetails["image_input"])
	assert.NotContains(t, published.Total.TokenDetails, "image_output")
	assert.EqualValues(t, 100, published.Total.NetQuota)
	require.NoError(t, db.Model(&billingReportRebuild{}).Count(&pending).Error)
	assert.Zero(t, pending)
	assert.Error(t, RequestHistoricalImageReportRepair(ctx, current.Date, DailyReportUsage, current.Usage.Generation))

	require.NoError(t, RequestHistoricalImageReportRepair(ctx, current.Date, DailyReportBilling, current.Billing.Generation))
	scopes, err = DailyReportScopes(ctx, start, today, today+4*3600, false)
	require.NoError(t, err)
	require.Equal(t, []DailyReportScope{{Start: start, Kind: DailyReportBilling}}, scopes)
	revisions, err = DailyReportRebuildRevisions(ctx, scopes)
	require.NoError(t, err)
	require.NoError(t, BuildBillingReportDay(StageDailyReport(ctx), start, taskID, runner, nil, freeze))
	require.NoError(t, PublishScheduledDailyReport(ctx, scopes, taskID, runner, start, revisions))
	both, err := InspectHistoricalImageReports(ctx, day)
	require.NoError(t, err)
	assert.Equal(t, current.Usage.Generation, both.Usage.Generation)
	assert.NotEqual(t, current.Billing.Generation, both.Billing.Generation)
	assert.Equal(t, "equivalent", both.Billing.Status)
}

func TestDailyReportRebuildsUnpublishedSameVersionCandidateWithOldImageRules(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	ctx := t.Context()
	const taskID, runner = "billing-test", "runner"
	log := Log{UserId: 7, ModelName: "image", Type: LogTypeConsume, CreatedAt: start + 10, Quota: 100}
	require.NoError(t, db.Create(&log).Error)
	require.NoError(t, BuildBillingReportDay(ctx, start, taskID, runner, nil, nil))
	var original billingReportHead
	require.NoError(t, db.Where("start = ?", start).Take(&original).Error)
	require.NoError(t, BuildBillingReportDay(StageDailyReport(ctx), start, taskID, runner, nil, nil))
	scope := DailyReportScope{Start: start, Kind: DailyReportBilling}
	require.NoError(t, db.Model(&dailyReportStage{}).Where("start = ? AND kind = ?", start, scope.Kind).
		Update("copying_release_version", 0).Error)
	ready, err := GetDailyReportStage(ctx, scope, 0)
	require.NoError(t, err)
	assert.False(t, ready)
	var current billingReportHead
	require.NoError(t, db.Where("start = ?", start).Take(&current).Error)
	assert.Equal(t, original.Generation, current.Generation)
	require.NoError(t, BuildBillingReportDay(StageDailyReport(ctx), start, taskID, runner, nil, nil))
	ready, err = GetDailyReportStage(ctx, scope, 0)
	require.NoError(t, err)
	assert.True(t, ready)
}
