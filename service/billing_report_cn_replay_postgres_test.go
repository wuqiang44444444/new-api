//go:build reportbench

package service

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Start each subtest on a fresh, isolated copy of the same CN database.
// Reuse one historical three-minute arrival sequence for the whole window.
const cnReplayDuration = 4*time.Minute + 15*time.Second

type billingReplayArrival struct {
	offset  time.Duration
	account int
}

type billingCNReplay struct {
	cleanupObservations map[string]int
	percentile          float64
	arrivals            []billingReplayArrival
	initial, deleted    int64
	batches             int64
	timings             model.BillingReportCleanupBatch
	passes              int
	heads               map[int64]string
}

func TestBillingCNReplay(t *testing.T) {
	dsn := os.Getenv("TEST_DAILY_REPORT_WORKER_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("requires a fresh disposable CN clone for each arm")
	}
	for _, load := range []struct {
		name       string
		percentile float64
	}{{"usual", 0.5}, {"higher", 0.9}} {
		for _, limit := range []int{0, model.BillingReportCleanupBatchSize} {
			t.Run(fmt.Sprintf("%s-%d", load.name, limit), func(t *testing.T) {
				replay := billingCNReplay{percentile: load.percentile}
				runBillingBacklogWindow(t, dsn, 0, limit, 0, "", &replay)
			})
		}
	}
}

func (r *billingCNReplay) load(t *testing.T, db *gorm.DB) int {
	t.Helper()
	// The request ID embeds arrival time. Export only a relative offset and a
	// dense account number. Drop edge minutes and duplicate consume records.
	const traceSQL = `WITH recent AS MATERIALIZED (
		SELECT request_id,user_id,type FROM logs ORDER BY id DESC LIMIT 100000
	), events AS MATERIALIZED (
		SELECT DISTINCT ON (request_id) left(request_id,12) AS minute,
			substring(request_id,13,2)::bigint*1000000000 + substring(request_id,15,9)::bigint AS offset_ns,user_id,request_id
		FROM recent WHERE request_id ~ '^[0-9]{23}' AND user_id > 0
		AND type=2
		ORDER BY request_id,user_id
	), minutes AS (
		SELECT minute,count(*) AS rpm FROM events GROUP BY minute
	), windows AS (
		SELECT minute,lead(minute,2) OVER w AS last_minute,
			min(rpm) OVER w AS lo,max(rpm) OVER w AS hi,avg(rpm) OVER w AS mean
		FROM minutes WINDOW w AS (ORDER BY minute ROWS BETWEEN CURRENT ROW AND 2 FOLLOWING)
	), ranked AS (
		SELECT *,percent_rank() OVER (ORDER BY mean,minute) AS rank FROM windows
		WHERE lo>100 AND hi<=lo*1.25 AND minute>(SELECT min(minute) FROM minutes)
		AND last_minute<(SELECT max(minute) FROM minutes)
		AND to_timestamp(last_minute,'YYYYMMDDHH24MI')-to_timestamp(minute,'YYYYMMDDHH24MI')=interval '2 minutes'
	), picked AS (SELECT * FROM ranked ORDER BY abs(rank-?),minute LIMIT 1)
	SELECT ((extract(epoch from to_timestamp(e.minute,'YYYYMMDDHH24MI')-to_timestamp(p.minute,'YYYYMMDDHH24MI'))*1000000000)::bigint + e.offset_ns) AS offset_ns,
		dense_rank() OVER (ORDER BY e.user_id)-1 AS account
	FROM events e JOIN picked p ON e.minute BETWEEN p.minute AND p.last_minute ORDER BY offset_ns,account`
	var rows []struct {
		OffsetNS int64
		Account  int
	}
	require.NoError(t, db.Raw(traceSQL, r.percentile).Scan(&rows).Error)
	require.NotEmpty(t, rows, "requires three consecutive stable minutes above 100 RPM")
	var counts [3]int
	var clients int
	for _, e := range rows {
		counts[time.Duration(e.OffsetNS)/time.Minute]++
		clients = max(clients, e.Account+1)
	}
	for off := time.Duration(0); off < cnReplayDuration; off += 3 * time.Minute {
		for _, e := range rows {
			at := off + time.Duration(e.OffsetNS)
			if at < cnReplayDuration {
				r.arrivals = append(r.arrivals, billingReplayArrival{at, e.Account})
			}
		}
	}
	require.NoError(t, model.MigrateDailyReports(db))
	r.initial = cnEligibleLines(t, db)
	r.heads = cnReplayHeads(t, db)
	r.cleanupObservations = make(map[string]int)
	t.Logf("CN_REPLAY source_rpm=%v accounts=%d initial_eligible=%d", counts, clients, r.initial)
	return clients
}

func cnReplayHeads(t *testing.T, db *gorm.DB) map[int64]string {
	t.Helper()
	var rows []struct {
		Start      int64
		Generation string
	}
	require.NoError(t, db.Table("billing_report_heads").Find(&rows).Error)
	heads := make(map[int64]string, len(rows))
	for _, row := range rows {
		heads[row.Start] = row.Generation
	}
	return heads
}

func cnEligibleLines(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	var count int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM billing_report_lines l JOIN billing_report_generations g ON g.id=l.generation
	WHERE g.published IS NOT TRUE AND (g.retired_at IS NULL OR g.retired_at<extract(epoch from now())-60)
	AND NOT EXISTS(SELECT FROM billing_report_heads h WHERE h.generation=g.id)
	AND NOT EXISTS(SELECT FROM daily_report_stages s WHERE s.generation=g.id)
	AND NOT EXISTS(SELECT FROM daily_report_export_references r JOIN customer_export_jobs j ON j.job_id=r.job_id
	WHERE r.generation=g.id AND j.status IN ('queued','running','cancelling'))`).Scan(&count).Error)
	return count
}

func (r *billingCNReplay) runScheduled(ctx context.Context, limit int) error {
	task := &model.SystemTask{TaskID: "backlog-window"}
	for ctx.Err() == nil {
		b, err := newDailyReportBudget(ctx)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			return err
		}
		var lastSample time.Time
		admit := b.admission
		b.admission = func(ctx context.Context) reportAdmissionDecision {
			decision := admit(ctx)
			cleanup, _ := ctx.Value(billingReportCleanupWorkKey{}).(bool)
			if cleanup && decision.at.After(lastSample) {
				lastSample = decision.at
				switch {
				case decision.calibrating:
					r.cleanupObservations["calibrating"]++
				case decision.cleanupBurst:
					r.cleanupObservations["burst"]++
				case decision.pressure == reportHealthy:
					r.cleanupObservations["healthy"]++
				default:
					for _, reason := range decision.reasons {
						for _, field := range strings.Fields(reason) {
							if trigger, found := strings.CutPrefix(field, "trigger="); found {
								r.cleanupObservations[trigger]++
							}
						}
					}
				}
			}
			return decision
		}
		work := model.WithLowPriorityDailyReport(b.withWorkerContext(ctx))
		if limit == 0 {
			work = model.WithBillingReportCleanupBudget(work, 0, nil)
		}
		windowFull, err := runScheduledDailyReportPass(work, task, "fixture", b.gate)
		r.deleted += b.deletedLines
		r.batches += b.cleanupBatches
		r.timings.Selection += b.cleanupTimings.Selection
		r.timings.QuotaWait += b.cleanupTimings.QuotaWait
		r.timings.SlotWait += b.cleanupTimings.SlotWait
		r.timings.Delete += b.cleanupTimings.Delete
		b.finish()
		if ctx.Err() != nil {
			break
		}
		if err != nil {
			return err
		}
		r.passes++
		fmt.Printf("CN_PASS completed=%d committed=%d\n", r.passes, r.deleted)
		if !(windowFull && b.canContinueBillingCleanup(ctx)) && waitDailyReportBudget(ctx, usageReportHandler{}.Interval()) != nil {
			break
		}
	}
	return nil
}

func (r *billingCNReplay) report(t *testing.T, db *gorm.DB, elapsed time.Duration) {
	t.Helper()
	end := time.Now()
	heads := cnReplayHeads(t, db)
	var updates int
	var latestNewDay int64
	for day, id := range heads {
		if r.heads[day] != id {
			updates++
		}
		if _, exists := r.heads[day]; !exists {
			latestNewDay = max(latestNewDay, day)
		}
	}
	final := cnEligibleLines(t, db)
	t.Logf("CN_RESULT passes=%d committed=%d initial=%d final=%d net_per_s=%.2f head_updates=%d", r.passes, r.deleted, r.initial, final, float64(r.initial-final)/elapsed.Seconds(), updates)
	t.Logf("CN_RESULT cleanup_observations=%v", r.cleanupObservations)
	if latestNewDay > 0 {
		t.Logf("CN_DATE newest_newly_available_day=%d close_to_window_end_s=%d", latestNewDay, end.Unix()-latestNewDay-86400)
	}
}

// Observe a real PostgreSQL waiter between two commits in the same invocation.
func TestBillingCNReplayLockRecovery(t *testing.T) {
	dsn := os.Getenv("TEST_DAILY_REPORT_WORKER_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("requires disposable CN clone")
	}
	u, err := url.Parse(dsn)
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1", u.Hostname())
	require.Equal(t, "/report_backlog_bench", u.Path)
	t.Setenv("SQL_DSN", dsn)
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	main, logs := model.DB, model.LOG_DB
	model.DB, model.LOG_DB = db, db
	common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)
	defer func() { model.DB, model.LOG_DB = main, logs }()
	require.NoError(t, model.MigrateDailyReports(db))
	require.NoError(t, db.AutoMigrate(&model.SystemInstance{}))
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	source, closeSource, err := model.OpenUsageReportSource(ctx)
	require.NoError(t, err)
	defer closeSource()
	b, err := newDailyReportBudget(source)
	require.NoError(t, err)
	work := model.WithLowPriorityDailyReport(b.withWorkerContext(source))
	work = context.WithValue(work, dailyReportCleanupWorkKey{}, true)
	holder := db.WithContext(ctx).Begin()
	require.NoError(t, holder.Error)
	defer holder.Rollback()
	require.NoError(t, holder.Exec("SELECT pg_advisory_xact_lock(65471023)").Error)
	var waiter chan error
	defer func() {
		if waiter != nil {
			holder.Rollback()
			<-waiter
		}
	}()
	var atLock int64
	var held, released bool
	gate := func(ctx context.Context) error {
		if b.deletedLines > 0 && waiter == nil && !released {
			atLock = b.deletedLines
			waiter = make(chan error, 1)
			go func(result chan<- error) {
				result <- db.WithContext(ctx).Exec("SELECT pg_advisory_xact_lock(65471023)").Error
			}(waiter)
			var waiting bool
			require.Eventually(t, func() bool {
				return db.Raw("SELECT EXISTS(SELECT FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock' AND wait_event='advisory')").Scan(&waiting).Error == nil && waiting
			}, 2*time.Second, 10*time.Millisecond)
			// Wait for a fresh database sample before exercising the reduced budget.
			if err := waitDailyReportBudget(ctx, reportObservationInterval); err != nil {
				return err
			}
		}
		err := b.gate(ctx)
		if !released && slices.ContainsFunc(b.pauseReasons, func(s string) bool { return strings.Contains(s, "trigger=db_lock_waiters") }) {
			if err != nil {
				return err
			} // Concurrent severe pressure still takes precedence.
			if held {
				require.Greater(t, b.deletedLines, atLock)
				require.NoError(t, holder.Rollback().Error)
				waitErr := <-waiter
				waiter = nil
				require.NoError(t, waitErr)
				atLock = b.deletedLines
				released = true
			} else {
				atLock = b.deletedLines
				held = true
			}
		}
		if released && b.deletedLines > atLock {
			cancel()
			return ctx.Err()
		}
		return err
	}
	_, err = pruneBillingReportBacklog(work, time.Now().Unix(), gate)
	require.ErrorIs(t, err, context.Canceled)
	require.True(t, released)
	require.Greater(t, b.deletedLines, atLock)
	t.Logf("CN_LOCK rows_at_pressure=%d rows_after_recovery=%d", atLock, b.deletedLines)
}
