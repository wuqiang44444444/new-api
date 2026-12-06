//go:build reportbench

package model

import (
	"context"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Measure publication separately from fixture construction on a disposable
// physical clone. The copy represents a completed, immutable candidate.
func TestBillingReportBacklogMillionRowTakeover(t *testing.T) {
	dsn := os.Getenv("TEST_DAILY_REPORT_WORKER_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("requires the disposable CN clone")
	}
	u, err := url.Parse(dsn)
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1", u.Hostname())
	require.Equal(t, "/report_backlog_bench", u.Path)
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	oldMain, oldLog := DB, LOG_DB
	DB, LOG_DB = db, db
	pool, err := db.DB()
	require.NoError(t, err)
	defer func() { DB, LOG_DB = oldMain, oldLog; pool.Close() }()
	common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)
	require.NoError(t, InitBillingStatementSourceTracking())
	require.True(t, ShouldTrackBillingStatementRevision())
	require.NoError(t, db.AutoMigrate(&dailyReportStage{}))
	var old billingReportGeneration
	require.NoError(t, db.Table("billing_report_generations AS g").Select("g.*").Joins("JOIN billing_report_heads h ON h.generation=g.id").Where("g.rows = ?", 1574210).Take(&old).Error)
	task, owner := "backlog-million", "fixture"
	require.NoError(t, db.Save(&SystemTaskLock{Type: UsageReportTaskType, TaskID: task, LockedBy: owner, LockedUntil: time.Now().Add(time.Hour).Unix()}).Error)
	ctx := WithLowPriorityDailyReport(WithDailyReportRunObservation(t.Context(), task, owner, old.Start))
	next := old
	next.ID = common.GetUUID()
	next.AsOf = time.Now().Unix()
	next.CreatedAt = next.AsOf
	next.Published = false
	next.RetiredAt = 0
	next.OriginalReplayVersion = CustomerOriginalReplayVersion
	next.DetailProjectionVersion = CustomerBillingDetailProjectionVersion
	require.NoError(t, db.Create(&next).Error)
	for _, table := range []string{"billing_report_lines", "billing_report_customer_days", "billing_report_upstream_days", "daily_report_payload_parts"} {
		var columns string
		require.NoError(t, db.Raw("SELECT string_agg(quote_ident(attname), ',' ORDER BY attnum) FROM pg_attribute WHERE attrelid=CAST(? AS regclass) AND attnum>0 AND NOT attisdropped AND attname <> 'generation'", table).Scan(&columns).Error)
		require.NotEmpty(t, columns)
		insert := db.Exec("INSERT INTO "+table+" (generation,"+columns+") SELECT ?,"+columns+" FROM "+table+" WHERE generation=?", next.ID, old.ID)
		require.NoError(t, insert.Error)
		if table == "billing_report_lines" {
			require.Equal(t, old.Rows, insert.RowsAffected)
		}
	}
	require.NoError(t, db.Exec("ANALYZE billing_report_lines").Error)
	deps, err := dailyReportDependencies(ctx, old.Start, DailyReportBilling)
	require.NoError(t, err)
	source, err := readDailyReportDateCoverage(ctx, old.Start, DailyReportBilling, old.UpperLogID)
	require.NoError(t, err)
	require.Equal(t, old.Rows, source.Rows)
	stage := dailyReportStage{Start: old.Start, Kind: DailyReportBilling, Generation: next.ID, Previous: old.ID, AsOf: next.AsOf, UpperLogID: old.UpperLogID, SourceRows: source.Rows, SourceRevision: source.Revision, Dependencies: deps, Incomplete: old.Incomplete, IssueRows: &old.IssueRows, IssueRowsGeneration: next.ID, OriginalReplayVersion: next.OriginalReplayVersion, DetailProjectionVersion: next.DetailProjectionVersion}
	require.NoError(t, saveDailyReportStage(StageDailyReport(ctx), db, stage, task, owner))
	scopes := []DailyReportScope{{Start: old.Start, Kind: DailyReportBilling}}
	for _, interrupt := range []string{"funding_comparison", "publication", ""} {
		trial := WithDailyReportBatchExecutor(ctx, func(batch context.Context, _ bool, run func(context.Context) error) error {
			phase, _ := batch.Value(dailyReportPhaseKey{}).(string)
			if phase == "publication" && interrupt == phase {
				return ErrDailyReportResourcePressure
			}
			err := run(batch)
			if err == nil && phase == "funding_comparison" && interrupt == phase && DailyReportBatchLimit(batch) > 0 {
				return ErrDailyReportResourcePressure
			}
			return err
		})
		began := time.Now()
		err := PublishScheduledDailyReport(trial, scopes, task, owner, old.Start, nil)
		var head billingReportHead
		require.NoError(t, db.Where("start=?", old.Start).Take(&head).Error)
		if interrupt == "" {
			require.NoError(t, err)
			require.Equal(t, next.ID, head.Generation)
			t.Logf("PUBLISHED rows=%d elapsed=%s", source.Rows, time.Since(began))
			break
		}
		require.ErrorIs(t, err, ErrDailyReportResourcePressure)
		require.Equal(t, old.ID, head.Generation)
		var checkpoint dailyReportStage
		require.NoError(t, db.Where("generation=?", next.ID).Take(&checkpoint).Error)
		require.Positive(t, checkpoint.ComparisonRows)
		t.Logf("INTERRUPTED phase=%s verified_rows=%d elapsed=%s", interrupt, checkpoint.ComparisonRows, time.Since(began))
		owner += "x"
		require.NoError(t, db.Model(&SystemTaskLock{}).Where("type=?", UsageReportTaskType).Update("locked_by", owner).Error)
	}
}
