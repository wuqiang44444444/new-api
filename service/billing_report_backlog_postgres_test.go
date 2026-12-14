//go:build reportbench

package service

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Run only on a disposable physical copy. Each invocation measures one cold
// window using the production sampler, rate limiter, slot and deletion path.
func TestBillingReportBacklogPostgresWindow(t *testing.T) {
	dsn := os.Getenv("TEST_DAILY_REPORT_WORKER_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL clone")
	}
	for _, clients := range []int{1, 4} {
		for _, capRows := range []int{0, model.BillingReportCleanupBatchSize} {
			t.Run(fmt.Sprintf("steady-%d-%d", clients, capRows), func(t *testing.T) {
				runBillingBacklogWindow(t, dsn, clients, capRows, 0, "", nil)
			})
		}
	}
	for _, capRows := range []int{0, model.BillingReportCleanupBatchSize} {
		for _, shape := range []string{"direct", "trickle"} {
			clients := 1
			if shape == "trickle" {
				clients = 4
			}
			t.Run(fmt.Sprintf("idle-%d-%s", capRows, shape), func(t *testing.T) {
				runBillingBacklogWindow(t, dsn, clients, capRows, 95, shape, nil)
			})
		}
	}
}

// Run each arm in its own process with a fresh loopback database. Keep the
// schema (including log indexes), settlement mix and arrival times identical.
func TestSettlementWriteBaseline(t *testing.T) {
	dsn := os.Getenv("TEST_DAILY_REPORT_WORKER_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("requires an isolated report_backlog_bench database per run")
	}
	for _, mode := range []string{"untracked"} {
		for _, clients := range []int{1, 4} {
			t.Run(fmt.Sprintf("%s-%d", mode, clients), func(t *testing.T) {
				runBillingBacklogWindow(t, dsn, clients, 0, 0, mode, nil)
			})
		}
	}
}

func runBillingBacklogWindow(t *testing.T, dsn string, clients, capRows, idleSeconds int, shape string, replay *billingCNReplay) {
	u, err := url.Parse(dsn)
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1", u.Hostname())
	require.Equal(t, "/report_backlog_bench", u.Path)
	t.Setenv("SQL_DSN", dsn)
	db, err := gorm.Open(postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true}), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	oldMain, oldLog, oldLogging := model.DB, model.LOG_DB, common.LogConsumeEnabled
	model.DB, model.LOG_DB = db, db
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { model.DB, model.LOG_DB, common.LogConsumeEnabled = oldMain, oldLog, oldLogging; pool.Close() })
	// Refuse to compare an arm on a database already modified by this fixture.
	var used bool
	require.NoError(t, db.Raw("SELECT EXISTS (SELECT FROM channels WHERE name='backlog synthetic requests')").Scan(&used).Error)
	require.False(t, used, "restore the isolated database before each replay arm")
	common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)
	foregroundOnly := shape == "tracked" || shape == "untracked"
	tracked := shape == "tracked"
	if foregroundOnly {
		// The WAL sample and revision count require a schema-only template.
		var populated bool
		require.NoError(t, db.Raw("SELECT EXISTS (SELECT FROM logs) OR EXISTS (SELECT FROM users)").Scan(&populated).Error)
		require.False(t, populated, "use an empty schema for each foreground measurement")
	}
	require.False(t, tracked, "legacy tracking is no longer supported")

	common.LogConsumeEnabled = true
	const initial = 10000000
	type customer struct {
		user  model.User
		token model.Token
	}
	if replay != nil {
		clients = replay.load(t, db)
	}
	accounts := make([]customer, clients)
	for i := range accounts {
		a := &accounts[i]
		suffix := common.GetUUID()
		a.user = model.User{Username: "bench" + suffix[:12], AffCode: suffix[:6], Quota: initial}
		require.NoError(t, db.Create(&a.user).Error)
		a.token = model.Token{UserId: a.user.Id, Key: suffix, RemainQuota: initial}
		require.NoError(t, db.Create(&a.token).Error)
	}
	channel := model.Channel{Name: "backlog synthetic requests", Key: "fixture"}
	require.NoError(t, db.Create(&channel).Error)
	ctx, closeSource, err := model.OpenUsageReportSource(t.Context())
	require.NoError(t, err)
	defer closeSource()
	budget, err := newDailyReportBudget(ctx)
	require.NoError(t, err)
	require.NoError(t, db.Save(&model.SystemTaskLock{Type: model.UsageReportTaskType, TaskID: "backlog-window", LockedBy: "fixture", LockedUntil: time.Now().Add(10 * time.Minute).Unix()}).Error)
	work := model.WithDailyReportRunObservation(model.WithLowPriorityDailyReport(budget.withWorkerContext(ctx)), "backlog-window", "fixture", 0)
	work = context.WithValue(work, dailyReportCleanupWorkKey{}, true)
	if capRows == 0 {
		work = model.WithBillingReportCleanupBudget(work, 0, nil)
	}
	seed := accounts[0]
	warm, _ := gin.CreateTestContext(httptest.NewRecorder())
	warm.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	model.RecordConsumeLog(warm, seed.user.Id, model.RecordConsumeLogParams{Quota: 0, TokenId: seed.token.Id, ModelName: "fixture"})
	require.Nil(t, db.Callback().Create().Get("billing_statement:created"))
	type measurement struct {
		settle, log, request time.Duration
		cost                 int
		id                   string
		user                 int
		refunded             bool
		started              time.Time
		wave                 int
	}
	workers, requests := 4, 360
	spacing := 160 * time.Millisecond
	if idleSeconds > 0 {
		workers, requests, spacing = 24, 60, 960*time.Millisecond
	}
	totalRequests := workers * requests
	if replay != nil {
		totalRequests = len(replay.arrivals)
	}
	samples := make(chan measurement, totalRequests)
	failures := make(chan error, totalRequests)
	var wg sync.WaitGroup
	var walStart string
	require.NoError(t, db.Raw("SELECT pg_current_wal_lsn()::text").Scan(&walStart).Error)
	waits := pool.Stats().WaitCount
	// The burst begins while an admitted delete owns the shared slot. Capture
	// issued batches on the worker goroutine, separately from committed rows.
	if replay != nil {
		t.Log("CN_WINDOW starting foreground and scheduled worker")
	}
	start := time.Now()
	threshold := start.Add(time.Duration(idleSeconds) * time.Second)
	type issuedBatch struct {
		at, finished time.Time
		committed    int64
	}
	var issued []issuedBatch
	var pressureAt []time.Time
	recordPressure := func(err error) error {
		if errors.Is(err, model.ErrDailyReportResourcePressure) {
			pressureAt = append(pressureAt, time.Now())
		}
		return err
	}
	gate := func(ctx context.Context) error { return recordPressure(budget.gate(ctx)) }
	work = model.WithDailyReportWorkerBudget(work, gate, func(ctx context.Context, rows int) error {
		return recordPressure(budget.pace(ctx, rows))
	})
	var signal sync.Once
	burst := make(chan time.Time, 1)
	foregroundReady := make(chan struct{})
	var firstArrival sync.Once
	work = model.WithDailyReportBatchExecutor(work, func(ctx context.Context, park bool, run func(context.Context) error) error {
		return recordPressure(budget.execute(ctx, park, func(batch context.Context) error {
			if model.DailyReportBatchLimit(ctx) == 3*time.Second {
				at := time.Now()
				issued = append(issued, issuedBatch{at: at, committed: budget.deletedLines})
				index := len(issued) - 1
				defer func() { issued[index].finished = time.Now() }()
				if idleSeconds > 0 && !at.Before(threshold) {
					signal.Do(func() {
						burst <- at
						select {
						case <-foregroundReady:
						case <-batch.Done():
						}
					})
				}
			}
			return run(batch)
		}))
	})
	deadline := threshold.Add(time.Duration(requests) * spacing)
	if replay != nil {
		deadline = start.Add(cnReplayDuration)
	}
	if idleSeconds > 0 {
		deadline = deadline.Add(5 * time.Second)
	}
	if replay != nil {
		work = ctx
	}
	window, stop := context.WithDeadline(work, deadline)
	defer stop()
	type lockObservation struct {
		samples, waiting, maxWaiters int
		err                          error
	}
	lockResult := make(chan lockObservation, 1)
	go func() {
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		var result lockObservation
		observedDates := make(map[int64]bool)
		if replay != nil {
			for day := range replay.heads {
				observedDates[day] = true
			}
		}
		for {
			select {
			case <-window.Done():
				lockResult <- result
				return
			case <-ticker.C:
				var waiters int
				err := db.WithContext(window).Raw("SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock'").Scan(&waiters).Error
				if err != nil {
					if window.Err() == nil {
						result.err = err
					}
					lockResult <- result
					return
				}
				result.samples++
				if replay != nil && result.samples%4 == 0 {
					var starts []int64
					if err := db.WithContext(window).Table("billing_report_heads").Pluck("start", &starts).Error; err != nil {
						if window.Err() == nil {
							result.err = err
						}
						lockResult <- result
						return
					}
					for _, day := range starts {
						if _, known := observedDates[day]; !known {
							t.Logf("CN_DATE day=%d seen_after_s=%.1f close_to_seen_s=%d", day, time.Since(start).Seconds(), time.Now().Unix()-day-86400)
							observedDates[day] = true
						}
					}
				}
				if waiters > 0 {
					result.waiting++
					result.maxWaiters = max(result.maxWaiters, waiters)
				}
			}
		}
	}()
	done := make(chan error, 1)
	go func() {
		if foregroundOnly {
			<-window.Done()
			done <- nil
			return
		}
		if replay != nil {
			done <- replay.runScheduled(window, capRows)
			return
		}
		for window.Err() == nil {
			_, err := pruneBillingReportBacklog(window, time.Now().Unix(), gate)
			if err != nil && !errors.Is(err, model.ErrDailyReportResourcePressure) && window.Err() == nil {
				done <- err
				return
			}
			if waitDailyReportBudget(window, reportObservationInterval) != nil {
				break
			}
		}
		done <- nil
	}()
	burstStart := start
	if idleSeconds > 0 {
		timer := time.NewTimer(time.Until(threshold.Add(4 * time.Second)))
		select {
		case burstStart = <-burst:
			timer.Stop()
		case burstStart = <-timer.C:
		}
	}
	settleRequest := func(a customer, n int) {
		called := time.Now()
		fg := common.BeginReportForeground(common.ReportForegroundRequest)
		if n == 0 {
			firstArrival.Do(func() { close(foregroundReady) })
		}
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
		id := common.GetUUID()
		c.Set(common.RequestIdKey, id)
		info := &relaycommon.RelayInfo{UserId: a.user.Id, TokenId: a.token.Id, TokenKey: a.token.Key, ForcePreConsume: true}
		info.UserSetting.BillingPreference = "wallet_only"
		if err := PreConsumeBilling(c, 100, info); err != nil {
			fg.Finish(true)
			failures <- fmt.Errorf("preconsume failed")
			return
		}
		before := time.Now()
		err := SettleBilling(c, info, 70)
		settled := time.Since(before)
		if err != nil {
			fg.Finish(true)
			failures <- err
			return
		}
		before = time.Now()
		model.RecordConsumeLog(c, a.user.Id, model.RecordConsumeLogParams{Quota: 70, TokenId: a.token.Id, ChannelId: channel.Id, ModelName: "fixture"})
		written := time.Since(before)
		refund := n%20 == 0
		if refund {
			task := makeTask(a.user.Id, channel.Id, 70, a.token.Id, BillingSourceWallet, 0)
			task.TaskID = id
			if err := db.Create(task).Error; err != nil {
				fg.Finish(true)
				failures <- err
				return
			}
			if !RefundTaskQuota(c, task, "synthetic refund") {
				fg.Finish(true)
				failures <- fmt.Errorf("refund failed")
				return
			}
		}
		fg.Finish(false)
		samples <- measurement{settled, written, time.Since(called), 70, id, a.user.Id, refund, called, n}
	}
	if replay != nil {
		for i, event := range replay.arrivals {
			time.Sleep(time.Until(start.Add(event.offset)))
			wg.Add(1)
			go func() {
				defer wg.Done()
				settleRequest(accounts[event.account], i)
			}()
		}
	} else {
		for worker := 0; worker < workers; worker++ {
			workerStart := burstStart
			if shape == "trickle" && worker >= 2 {
				workerStart = workerStart.Add(3 * time.Second)
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				for n := 0; n < requests; n++ {
					time.Sleep(time.Until(workerStart.Add(time.Duration(n) * spacing)))
					settleRequest(accounts[worker%clients], n)
				}
			}()
		}
	}
	wg.Wait()
	close(samples)
	close(failures)
	require.NoError(t, <-done)
	elapsed := time.Since(start)
	locks := <-lockResult
	require.NoError(t, locks.err)
	t.Logf("LOCK observations=%d samples_waiting=%d max_waiters=%d", locks.samples, locks.waiting, locks.maxWaiters)
	for err := range failures {
		require.NoError(t, err)
	}
	var settled, written, requestsElapsed []time.Duration
	byID := map[string]measurement{}
	consumptions := map[int]int{}
	net := map[int]int{}
	refunds := map[int]int{}
	var firstAt time.Time
	var first, firstWave time.Duration
	for m := range samples {
		if firstAt.IsZero() || m.started.Before(firstAt) {
			firstAt, first = m.started, m.request
		}
		if m.wave == 0 {
			firstWave = max(firstWave, m.request)
		}
		byID[m.id] = m
		consumptions[m.user]++
		if m.refunded {
			refunds[m.user]++
		} else {
			net[m.user] += m.cost
		}
		settled = append(settled, m.settle)
		written = append(written, m.log)
		requestsElapsed = append(requestsElapsed, m.request)
	}
	require.Len(t, byID, totalRequests)
	for _, a := range accounts {
		var user model.User
		var token model.Token
		require.NoError(t, db.Select("id", "quota").First(&user, a.user.Id).Error)
		require.NoError(t, db.Select("id", "remain_quota").First(&token, a.token.Id).Error)
		require.Equal(t, initial-net[a.user.Id], user.Quota)
		require.Equal(t, user.Quota, token.RemainQuota)
		var logs []struct {
			RequestId   string
			Quota, Type int
			Other       string
		}
		require.NoError(t, db.Model(&model.Log{}).Select("request_id", "quota", "type", "other").Where("user_id = ? AND quota > 0", a.user.Id).Find(&logs).Error)
		seenConsumption, seenRefund := map[string]bool{}, map[string]bool{}
		for _, log := range logs {
			id := log.RequestId
			if log.Type == model.LogTypeRefund {
				var other struct {
					TaskID string `json:"task_id"`
				}
				require.NoError(t, common.UnmarshalJsonStr(log.Other, &other))
				id = other.TaskID
				require.True(t, byID[id].refunded)
				require.False(t, seenRefund[id])
				seenRefund[id] = true
			} else {
				require.Equal(t, model.LogTypeConsume, log.Type)
				require.False(t, seenConsumption[id])
				seenConsumption[id] = true
			}
			require.Equal(t, a.user.Id, byID[id].user)
			require.Equal(t, byID[id].cost, log.Quota)
		}
		require.Len(t, logs, consumptions[a.user.Id]+refunds[a.user.Id])
		require.Len(t, seenRefund, refunds[a.user.Id])
	}

	for _, d := range [][]time.Duration{settled, written, requestsElapsed} {
		slices.Sort(d)
	}
	if idleSeconds > 0 {
		var steady int
		var steadyRows, idleRows int64
		var lastIdleCommit time.Duration
		for i, batch := range issued {
			nextCount := budget.deletedLines
			if i+1 < len(issued) {
				nextCount = issued[i+1].committed
			}
			rows := nextCount - batch.committed
			if rows == 0 || batch.finished.After(burstStart) {
				continue
			}
			idleRows += rows
			lastIdleCommit = batch.finished.Sub(start)
			if batch.finished.After(burstStart.Add(-10 * time.Second)) {
				steady++
				steadyRows += rows
			}
		}
		burstArrival := firstAt
		if shape == "trickle" {
			burstArrival = burstStart.Add(3 * time.Second)
		}
		for _, p := range pressureAt {
			if !p.Before(burstArrival) {
				last := burstStart
				var inflightEnd time.Duration
				grants := 0
				for _, batch := range issued {
					if !batch.at.After(burstArrival) && batch.finished.After(burstArrival) {
						inflightEnd = batch.finished.Sub(burstArrival)
					}
					if !batch.at.Before(burstArrival) && batch.at.Before(p) {
						grants++
						last = batch.at
					}
				}
				t.Logf("BURST observation_delay=%s grants_before_observation=%d last_issue_after_arrival=%s inflight_finish_after_arrival=%s", p.Sub(burstArrival), grants, max(0, last.Sub(burstArrival)), inflightEnd)
				break
			}
		}
		t.Logf("IDLE idle_seconds=%d committed_before_burst=%d last_idle_commit=%s steady_batches_last_10s=%d actual_rows_last_10s=%d first_burst_after=%s", idleSeconds, idleRows, lastIdleCommit, steady, steadyRows, burstStart.Sub(start))
	}
	if replay != nil {
		replay.report(t, db, elapsed)
		budget.deletedLines, budget.cleanupBatches, budget.cleanupTimings = replay.deleted, replay.batches, replay.timings
	}
	var wal int64
	require.NoError(t, db.Raw("SELECT pg_wal_lsn_diff(pg_current_wal_lsn(), ?::pg_lsn)::bigint", walStart).Scan(&wal).Error)
	if foregroundOnly {
		t.Logf("BASELINE mode=%s requests_per_second=%.2f wal_bytes_per_request=%.2f", shape, float64(totalRequests)/elapsed.Seconds(), float64(wal)/float64(totalRequests))
	}
	idx95, idx99 := (len(settled)*95+99)/100-1, (len(settled)*99+99)/100-1
	t.Logf("WINDOW clients=%d cap=%d requests=%d elapsed=%s deleted=%d rows_per_second=%.1f request_p95=%s request_p99=%s settle_p95=%s settle_p99=%s log_p95=%s log_p99=%s wal_bytes=%d foreground_pool_waits=%d first_request=%s first_wave_max=%s batches=%d select_ms=%d quota_ms=%d slot_ms=%d delete_ms=%d", clients, capRows, len(settled), elapsed, budget.deletedLines, float64(budget.deletedLines)/elapsed.Seconds(), requestsElapsed[idx95], requestsElapsed[idx99], settled[idx95], settled[idx99], written[idx95], written[idx99], wal, pool.Stats().WaitCount-waits, first, firstWave, budget.cleanupBatches, budget.cleanupTimings.Selection.Milliseconds(), budget.cleanupTimings.QuotaWait.Milliseconds(), budget.cleanupTimings.SlotWait.Milliseconds(), budget.cleanupTimings.Delete.Milliseconds())
}
