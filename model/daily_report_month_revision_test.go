package model

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDailyReportUpgradePreservesVerifiedDayWhileMonthRevisionIsUnverified(t *testing.T) {
	for _, tc := range []struct {
		name              string
		rebuild           bool
		openBaseline      bool
		advanceLogUpper   bool
		lateCharge        bool
		cleanupStatus     SystemTaskStatus
		newerCleanups     bool
		latePartial       bool
		clearedPartial    bool
		automaticResume   bool
		alreadyDue        bool
		otherSourceLoss   bool
		missingPriorLines bool
		changeBillingLine bool
		publish           bool
	}{
		{name: "published boundary preserved", advanceLogUpper: true, publish: true},
		{name: "deployment retries eligible month fence once", automaticResume: true, publish: true},
		{name: "deployment keeps already due ordering", automaticResume: true, alreadyDue: true, publish: true},
		{name: "unchanged log upper", publish: true},
		{name: "late charge enters month without dropping the day", lateCharge: true, publish: true},
		{name: "deployment retries a candidate with a late charge", lateCharge: true, automaticResume: true, publish: true},
		{name: "late charge cannot hide a changed prior charge", lateCharge: true, changeBillingLine: true},
		{name: "same version usage", advanceLogUpper: true, rebuild: true},
		{name: "previous day still open", advanceLogUpper: true, openBaseline: true},
		{name: "overlapping failed cleanup", advanceLogUpper: true, cleanupStatus: SystemTaskStatusFailed},
		{name: "overlapping pending cleanup", cleanupStatus: SystemTaskStatusPending},
		{name: "overlapping cleanup beyond first page", cleanupStatus: SystemTaskStatusSucceeded, newerCleanups: true},
		{name: "month checked after candidate was staged", latePartial: true, publish: true},
		{name: "cleared mark invalidates parked incomplete candidates", clearedPartial: true},
		{name: "month also has known source loss", advanceLogUpper: true, otherSourceLoss: true},
		{name: "previous billing lines missing", advanceLogUpper: true, missingPriorLines: true},
		{name: "candidate changed a charge", advanceLogUpper: true, changeBillingLine: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, start, _ := setupBillingReportTest(t)
			require.NoError(t, migrateBillingStatementVersionDB())
			require.NoError(t, InitBillingStatementSourceTracking())
			ctx := t.Context()
			const taskID, runnerID, userID = "billing-test", "runner", 7
			date := time.Unix(start, 0).In(UsageAnalyticsZone()).Format(time.DateOnly)
			scopes := []DailyReportScope{{Start: start, Kind: DailyReportBilling}, {Start: start, Kind: DailyReportUsage}}
			log := Log{UserId: userID, TokenId: 11, ModelName: "text", Type: LogTypeConsume, CreatedAt: start + 1,
				Quota: 100, PromptTokens: 10, CompletionTokens: 5, RequestId: "recorded-consumption"}
			require.NoError(t, db.Create(&log).Error)
			require.NoError(t, db.Create(&Log{UserId: userID, Type: LogTypeError, CreatedAt: start + 2}).Error)

			build := func() {
				staged, err := WithDailyReportLogBoundary(StageDailyReport(ctx))
				require.NoError(t, err)
				require.NoError(t, BuildBillingReportDay(staged, start, taskID, runnerID, nil, nil))
				require.NoError(t, BuildUsageReportDay(staged, date, taskID, runnerID, nil))
			}
			build()
			require.NoError(t, PublishDailyReportStages(ctx, scopes, taskID, runnerID))
			var oldBilling billingReportHead
			var oldUsage usageReportDay
			require.NoError(t, db.Where("start = ?", start).Take(&oldBilling).Error)
			require.NoError(t, db.Where("start = ?", start).Take(&oldUsage).Error)
			require.NoError(t, db.Model(&billingReportGeneration{}).Where("id = ?", oldBilling.Generation).
				Updates(map[string]any{"original_replay_version": 12, "detail_projection_version": 0}).Error)
			if !tc.rebuild {
				require.NoError(t, db.Model(&oldUsage).Update("meter_version", 10).Error)
			}
			if tc.openBaseline {
				require.NoError(t, db.Model(&oldUsage).Update("as_of", start+billingReportDaySeconds).Error)
			}
			if tc.missingPriorLines {
				require.NoError(t, db.Where("generation = ?", oldBilling.Generation).Delete(&billingReportLine{}).Error)
			}

			markPartial := func() {
				require.NoError(t, upsertBillingStatementRetentionTx(db, userID, start, BillingStatementRetentionPartial,
					"source revision unavailable; verification required", time.Now().Unix()))
			}
			if !tc.latePartial {
				markPartial()
			}
			if tc.cleanupStatus != "" {
				require.NoError(t, db.Create(&SystemTask{TaskID: "covering-log-cleanup", Type: SystemTaskTypeLogCleanup,
					Status: tc.cleanupStatus, Payload: fmt.Sprintf(`{"target_timestamp":%d}`, start+1)}).Error)
			}
			if tc.newerCleanups {
				tasks := make([]SystemTask, 100)
				for i := range tasks {
					tasks[i] = SystemTask{TaskID: fmt.Sprintf("older-cutoff-%d", i), Type: SystemTaskTypeLogCleanup,
						Status: SystemTaskStatusSucceeded, Payload: fmt.Sprintf(`{"target_timestamp":%d}`, start)}
				}
				require.NoError(t, db.CreateInBatches(tasks, 40).Error)
			}
			if tc.otherSourceLoss {
				require.NoError(t, upsertBillingStatementRetentionTx(db, userID+1, start, BillingStatementRetentionPartial,
					"source log write failed; verification required", time.Now().Unix()))
			}
			if tc.advanceLogUpper {
				require.NoError(t, db.Create(&Log{UserId: userID, Type: LogTypeError, CreatedAt: start + billingReportDaySeconds}).Error)
			}
			wantCharge := int64(log.Quota)
			wantBillingRows, wantUsageRows := int64(1), int64(2)
			if tc.lateCharge {
				late := Log{UserId: userID, TokenId: 11, ModelName: "text", Type: LogTypeConsume, CreatedAt: start + 3,
					Quota: 35, PromptTokens: 4, CompletionTokens: 2, RequestId: "late-consumption"}
				require.NoError(t, db.Create(&late).Error)
				wantCharge += int64(late.Quota)
				wantBillingRows++
				wantUsageRows++
			}
			build()
			if tc.latePartial {
				markPartial()
			}
			if tc.changeBillingLine {
				var candidate dailyReportStage
				require.NoError(t, db.Where("start = ? AND kind = ?", start, DailyReportBilling).Take(&candidate).Error)
				require.NoError(t, db.Model(&billingReportLine{}).
					Where("generation = ? AND source_id = ?", candidate.Generation, log.Id).Update("customer_charge", log.Quota+1).Error)
			}

			if tc.automaticResume {
				now := time.Now().In(UsageAnalyticsZone())
				today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).Unix()
				yesterday := today - billingReportDaySeconds
				require.NoError(t, db.Create(&usageReportDay{Start: yesterday, AsOf: now.Unix(), Generation: "recent-usage", MeterVersion: usageReportMeterVersion}).Error)
				require.NoError(t, db.Create(&billingReportHead{Start: yesterday, AsOf: now.Unix(), Generation: "recent-bill"}).Error)
				rows := wantBillingRows
				retryAt := now.Add(20 * time.Hour).Unix()
				if tc.alreadyDue {
					retryAt = now.Add(-time.Hour).Unix()
				}
				oldFailure := dailyReportRetry{Start: start, Kind: DailyReportBilling, CandidateRows: &rows,
					RetryAt: retryAt, ReleaseVersion: billingReportReleaseVersion, CoverageIssue: true, FailureReason: "coverage"}
				require.NoError(t, db.Create(&oldFailure).Error)
				ready, err := ResumeDailyReportCoverageRepairs(ctx, now, taskID, runnerID)
				require.NoError(t, err)
				require.True(t, ready)
				var admitted dailyReportRetry
				require.NoError(t, db.Where("start = ? AND kind = ?", start, DailyReportBilling).Take(&admitted).Error)
				assert.Equal(t, min(now.Unix(), retryAt), admitted.RetryAt)
				selected, _, due, _, err := NextDailyReportDay(ctx, today, now.Unix())
				require.NoError(t, err)
				require.True(t, due)
				require.Equal(t, start, selected)

				require.NoError(t, DeferDailyReportDate(ctx, start, DailyReportBilling, errDailyReportCoverageDecreased))
				ready, err = ResumeDailyReportCoverageRepairs(ctx, now, taskID, runnerID)
				require.NoError(t, err)
				require.False(t, ready, "restart does not advance a new failure")
			}

			if tc.clearedPartial {
				require.NoError(t, db.Model(&BillingStatementRetention{}).Where("user_id = ? AND period_start = ?", userID, start).
					Update("status", BillingStatementRetentionIntact).Error)
				require.ErrorIs(t, PublishScheduledDailyReport(ctx, scopes, taskID, runnerID, start, nil), errDailyReportSourceChanged)
				var remaining int64
				require.NoError(t, db.Model(&dailyReportStage{}).Where("start = ?", start).Count(&remaining).Error)
				assert.Zero(t, remaining)
				build()
				require.NoError(t, PublishScheduledDailyReport(ctx, scopes, taskID, runnerID, start, nil))
				_, published, err := ResolveBillingReport(ctx, start, start+billingReportDaySeconds-1, "")
				require.NoError(t, err)
				assert.Zero(t, published.IncompleteDays)
				assert.Equal(t, 1, published.PublishedDays)
				return
			}

			err := PublishScheduledDailyReport(ctx, scopes, taskID, runnerID, start, nil)
			var billing billingReportHead
			var usage usageReportDay
			require.NoError(t, db.Where("start = ?", start).Take(&billing).Error)
			require.NoError(t, db.Where("start = ?", start).Take(&usage).Error)
			if !tc.publish {
				require.ErrorIs(t, err, errDailyReportCoverageDecreased)
				assert.Equal(t, oldBilling.Generation, billing.Generation)
				assert.Equal(t, oldUsage.Generation, usage.Generation)
				return
			}

			require.NoError(t, err)
			assert.NotEqual(t, oldBilling.Generation, billing.Generation)
			assert.NotEqual(t, oldUsage.Generation, usage.Generation)
			assert.Equal(t, usageReportMeterVersion, usage.MeterVersion)
			assert.True(t, usage.Incomplete)
			assert.Equal(t, wantUsageRows, usage.SourceRows)
			var generation billingReportGeneration
			require.NoError(t, db.Where("id = ?", billing.Generation).Take(&generation).Error)
			assert.Equal(t, CustomerOriginalReplayVersion, generation.OriginalReplayVersion)
			assert.Equal(t, CustomerBillingDetailProjectionVersion, generation.DetailProjectionVersion)
			assert.True(t, generation.Incomplete)
			assert.Equal(t, wantBillingRows, generation.Rows)
			var line billingReportLine
			require.NoError(t, db.Where("generation = ? AND source_id = ?", billing.Generation, log.Id).Take(&line).Error)
			assert.EqualValues(t, log.Quota, line.CustomerCharge)
			monthEnd := time.Unix(start, 0).In(UsageAnalyticsZone()).AddDate(0, 1, 0).Unix() - 1
			billingCtx, billingReport, err := ResolveBillingReport(ctx, start, monthEnd, "")
			require.NoError(t, err)
			assert.Equal(t, 1, billingReport.IncompleteDays)
			assert.Equal(t, 1, billingReport.PublishedDays)
			assert.NotContains(t, billingReport.RebuildingDays, date)
			assert.NotContains(t, billingReport.MissingDays, date)
			statement, err := GetBillingCustomerStatement(billingCtx, userID, start, monthEnd, "api_key", 0, "", "")
			require.NoError(t, err)
			assert.Equal(t, wantCharge, statement.Summary.NetQuota)
			period, err := ResolveUsageAnalyticsPeriod("day", date, time.Now().Unix())
			require.NoError(t, err)
			usageSummary, usageReport, err := GetPublishedUsageCustomer(ctx, period, userID, "")
			require.NoError(t, err)
			assert.Equal(t, []string{date}, usageReport.IncompleteDays)
			assert.EqualValues(t, wantCharge, usageSummary.Total.NetQuota)
			assert.ErrorIs(t, VerifyBillingStatementRetention(ctx, userID, start), ErrBillingStatementSourceIncomplete)
		})
	}
}
