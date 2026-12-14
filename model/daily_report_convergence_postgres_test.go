//go:build reportbench

package model

import (
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Run in a fresh local database. Measure physical insert counts before
// pruning so a discarded generation cannot be hidden by a pointer switch.
func TestScheduledReportPostgresPressure(t *testing.T) {
	dsn := os.Getenv("TEST_BILLING_REPORT_DSN")
	if dsn == "" {
		t.Skip("requires disposable local PostgreSQL database")
	}
	u, err := url.Parse(dsn)
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1", u.Hostname())
	require.Equal(t, "/report_convergence", u.Path)
	db, base, _ := setupBillingReportTest(t)
	start := base - 120*86400
	setupActiveReportReview(t, db)
	require.NoError(t, db.Model(&SystemTaskLock{}).Where("type=?", UsageReportTaskType).Update("locked_until", time.Now().Add(time.Hour).Unix()).Error)
	require.NoError(t, db.Create(&Channel{Id: 21, Name: "test"}).Error)
	const rows = 30000
	require.NoError(t, db.Exec(`INSERT INTO logs (user_id,channel_id,token_id,type,created_at,quota,model_name,request_id,other)
 SELECT 7,21,1,?,?::bigint+i,100,'example','event-'||i,'{}' FROM generate_series(1,?) AS i`, LogTypeConsume, start, rows).Error)
	scopes := []DailyReportScope{{Start: start, Kind: DailyReportBilling}, {Start: start, Kind: DailyReportUsage}}
	ctx := WithLowPriorityDailyReport(t.Context())
	_, err = DiscoverCustomerOriginalReplayDays(ctx, base, base)
	require.NoError(t, err)
	var request billingReportRebuild
	require.NoError(t, db.First(&request).Error)
	require.Equal(t, start, request.Start)
	// Include database-acknowledged inserts even if the surrounding
	// transaction later rolls back. No concurrent writers use this fixture.
	writes := map[string]int64{}
	require.NoError(t, db.Callback().Create().After("gorm:create").Register("bench:report_inserts", func(tx *gorm.DB) {
		writes[tx.Statement.Table] += tx.RowsAffected
	}))
	measure := func(name string, work func(), generations, lines int64) {
		t.Helper()
		var lsn string
		require.NoError(t, db.Raw("SELECT pg_current_wal_insert_lsn()::text").Scan(&lsn).Error)
		began := time.Now()
		work()
		elapsed := time.Since(began)
		var wal int64
		require.NoError(t, db.Raw("SELECT pg_wal_lsn_diff(pg_current_wal_insert_lsn(),?)::bigint", lsn).Scan(&wal).Error)
		var total, unpublished, stages int64
		require.NoError(t, db.Model(&billingReportGeneration{}).Count(&total).Error)
		require.NoError(t, db.Model(&billingReportGeneration{}).Where("published=?", false).Count(&unpublished).Error)
		require.NoError(t, db.Model(&dailyReportStage{}).Count(&stages).Error)
		require.Equal(t, generations, writes["billing_report_generations"])
		require.Equal(t, generations, total)
		require.Zero(t, unpublished)
		require.Zero(t, stages)
		counts := map[string]int64{}
		for _, table := range []string{"billing_report_lines", "billing_report_customer_days", "billing_report_upstream_days", "usage_report_day_rows"} {
			var count int64
			require.NoError(t, db.Table(table).Count(&count).Error)
			require.Equal(t, count, writes[table], table)
			counts[table] = count
		}
		t.Logf("stage=%s elapsed=%s generations=%d unpublished=%d rows=%v wal_bytes=%d", name, elapsed, total, unpublished, counts, wal)
		require.Equal(t, lines, counts["billing_report_lines"])
		require.Equal(t, generations, counts["billing_report_customer_days"])
		require.Equal(t, generations, counts["billing_report_upstream_days"])
		require.Equal(t, 4*generations, counts["usage_report_day_rows"])
	}
	measure("backfill", func() { runScheduledReportFixture(t, start, scopes, nil) }, 1, rows)
	require.NoError(t, DiscoverLateBillingReportDays(ctx, base))
	measure("restoration", func() {
		require.NoError(t, db.Model(&billingReportGeneration{}).Where("start=?", start).Update("incomplete", true).Error)
		require.NoError(t, db.Model(&usageReportDay{}).Where("start=?", start).Update("incomplete", true).Error)
		require.NoError(t, mergeReportSource(db, billingReportRebuild{Start: start, SourceCheck: true}))
		runScheduledReportFixture(t, start, scopes, nil)
		restored, err := ordinaryReportDay(db, start)
		require.NoError(t, err)
		require.True(t, restored)
	}, 1, rows)
	measure("duplicates", func() {
		for range 100 {
			require.NoError(t, mergeReportSource(db, billingReportRebuild{Start: start, SourceCheck: true, SourcePage: "same"}))
		}
		runScheduledReportFixture(t, start, scopes, nil)
	}, 1, rows)
	measure("correction", func() {
		require.NoError(t, db.Exec(`INSERT INTO logs (user_id,channel_id,token_id,type,created_at,quota,model_name,request_id,other)
 SELECT 7,21,1,?,?::bigint+i,5,'example','late-'||i,'{}' FROM generate_series(1,50) AS i`, LogTypeConsume, start).Error)
		require.NoError(t, DiscoverLateBillingReportDays(ctx, base))
		runScheduledReportFixture(t, start, scopes, nil)
	}, 2, 2*rows+50)
	measure("review", func() {
		for _, want := range []BillingComparisonOutcome{ComparisonSaved, ComparisonSaved, ComparisonInactive} {
			var metrics BillingComparisonMetrics
			outcome, err := RunBillingComparison(WithBillingComparisonMetrics(ctx, &metrics), "compare", "runner", nil)
			require.NoError(t, err)
			require.Equal(t, want, outcome)
			t.Logf("phase=%s detail_rows=%d guard_rows=%d", metrics.Phase, metrics.DetailRows, metrics.GuardRows)
		}
	}, 2, 2*rows+50)
	measure("conflict", func() {
		require.NoError(t, db.Model(&Log{}).Where("request_id=?", "event-1").UpdateColumn("quota", 1).Error)
		for range 2 {
			build := WithScheduledReportRechecks(StageDailyReport(ctx))
			require.ErrorIs(t, BuildBillingReportDay(build, start, "billing-test", "runner", nil, nil), errBillingReviewConflict)
		}
	}, 2, 2*rows+50)
}
