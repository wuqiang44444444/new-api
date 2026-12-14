//go:build reportbench && !yuan_gateway_local_dev

package router

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Fixed arrivals keep the offered load independent of response times. Both
// controls surround the complete initial and review passes, including guards.
func measureContinuousReports(t *testing.T, ctx context.Context, probe *gorm.DB, send func(bool) (time.Duration, time.Duration, error), handlers *sync.WaitGroup, day, history int64, rps int) ([2][]relayMeasurements, int) {
	t.Helper()
	interval := time.Second / time.Duration(rps)
	const control = 90 * time.Second
	var windows [4]relayMeasurements
	var mu sync.Mutex
	var phase int
	var boundaries [4]time.Time
	// Charge slow completions to their arrival window, even after a switch.
	windowAt := func(at time.Time) int {
		i := phase
		for i > 0 && at.Before(boundaries[i]) {
			i--
		}
		return i
	}
	record := func(op common.ReportForegroundOperation, d time.Duration) {
		if op == common.ReportForegroundRequest {
			return
		}
		begin := time.Now().Add(-d)
		mu.Lock()
		defer mu.Unlock()
		idx := 3
		if op == common.ReportForegroundLog {
			idx = 4
		}
		w := &windows[windowAt(begin)]
		w.samples[idx] = append(w.samples[idx], d)
	}
	health, err := model.InspectBillingDatabase(ctx, probe)
	require.NoError(t, err)
	pool, err := model.DB.DB()
	require.NoError(t, err)
	waits := pool.Stats().WaitCount
	work, cancel := context.WithCancel(ctx)
	common.ReportBenchSample.Store(&record)
	defer common.ReportBenchSample.Store(nil)
	var clients sync.WaitGroup
	var blocked, probes int
	var probeErr error
	clients.Add(1)
	go func() {
		defer clients.Done()
		tick := time.NewTicker(200 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-work.Done():
				return
			case <-tick.C:
				links, err := reportBlockingSessions(ctx, probe)
				if err != nil {
					probeErr = err
					return
				}
				probes++
				for _, link := range links {
					if link.Waiter == "relay_fixture" && link.Holder != "relay_fixture" {
						blocked++
					}
				}
			}
		}
	}()
	var sent int
	var failures int
	var late, crossed [4]int
	origin := time.Now()
	start := origin
	clients.Add(1)
	go func() {
		defer clients.Done()
		for i := 0; ; i++ {
			at := origin.Add(time.Duration(i) * interval)
			select {
			case <-work.Done():
				return
			case <-time.After(time.Until(at)):
			}
			sent++
			clients.Add(1)
			go func() {
				defer clients.Done()
				delay := time.Since(at)
				stream := i%2 == 0
				first, d, err := send(stream)
				mu.Lock()
				defer mu.Unlock()
				if err != nil {
					failures++
					return
				}
				idx := windowAt(at)
				if idx != phase {
					crossed[idx]++
				}
				if delay >= interval {
					late[idx]++
				}
				// Count generator and client queueing in the observed latency.
				w := &windows[idx]
				if stream {
					w.samples[1] = append(w.samples[1], d+delay)
					w.samples[2] = append(w.samples[2], first+delay)
				} else {
					w.samples[0] = append(w.samples[0], d+delay)
				}
			}()
		}
	}()
	defer func() {
		cancel()
		clients.Wait()
		handlers.Wait()
		if t.Failed() {
			t.Logf("round=interrupted sent=%d failed=%d blocked=%d", sent, failures, blocked)
			for i, window := range windows {
				logContinuousWindow(t, i, window)
			}
		}
	}()
	for i := range windows {
		if i == 0 || i == 3 {
			<-time.After(control)
		} else {
			for attempt := 1; ; attempt++ {
				var stats model.BillingComparisonMetrics
				began := time.Now()
				out, err := service.BenchmarkBillingComparison(model.WithBillingComparisonMetrics(work, &stats), func() {})
				pressure := errors.Is(err, model.ErrDailyReportResourcePressure)
				t.Logf("round=%d attempt=%d comparison_ms=%d detail_batches=%d detail_rows=%d guard_rows=%d pressure=%t error_type=%T", i, attempt, time.Since(began).Milliseconds(), stats.DetailBatches, stats.DetailRows, stats.GuardRows, pressure, err)
				require.False(t, model.BillingComparisonSnapshotActive())
				if pressure {
					var saved, open int64
					require.NoError(t, probe.Table("billing_report_observations").Where("start=?", day).Count(&saved).Error)
					require.EqualValues(t, i-1, saved)
					require.NoError(t, probe.Raw("SELECT count(*) FROM pg_stat_activity WHERE application_name='report_fixture' AND xact_start IS NOT NULL").Scan(&open).Error)
					require.Zero(t, open)
					// Exercise recovery without dropping requests or excluding the
					// interrupted attempt from the measured window.
					if attempt < 3 {
						<-time.After(time.Second)
						continue
					}
				}
				require.NoError(t, err)
				require.Equal(t, model.ComparisonSaved, out)
				require.Equal(t, history, stats.DetailRows)
				if i == 2 {
					require.Equal(t, history, stats.GuardRows)
				}
				break
			}
		}
		mu.Lock()
		now := time.Now()
		windows[i].elapsed = now.Sub(start)
		start = now
		if i < 3 {
			phase++
			boundaries[phase] = now
		}
		mu.Unlock()
	}
	cancel()
	clients.Wait()
	handlers.Wait()
	t.Logf("round=continuous drain_ms=%d late=%v crossed=%v", time.Since(start).Milliseconds(), late, crossed)
	var trials [2][]relayMeasurements
	var counts [5]int
	for i, w := range windows {
		arm := 0
		if i == 1 || i == 2 {
			arm = 1
		}
		trials[arm] = append(trials[arm], w)
		for j, v := range w.samples {
			counts[j] += len(v)
			require.NotEmpty(t, v)
		}
		logContinuousWindow(t, i, w)
	}
	t.Logf("round=continuous offered_rps=%d sent=%d failed=%d pool_waits=%d", rps, sent, failures, pool.Stats().WaitCount-waits)
	t.Logf("round=continuous probes=%d blocked=%d", probes, blocked)
	require.NoError(t, probeErr)
	require.Positive(t, probes)
	require.Zero(t, blocked)
	require.Zero(t, failures)
	require.Equal(t, sent, counts[0]+counts[1])
	require.Equal(t, sent, counts[3])
	require.Equal(t, sent, counts[4])
	after, err := model.InspectBillingDatabase(ctx, probe)
	require.NoError(t, err)
	require.Equal(t, health.Deadlocks, after.Deadlocks)
	require.Zero(t, after.LockWaiters)
	return trials, sent
}

func logContinuousWindow(t *testing.T, i int, w relayMeasurements) {
	t.Helper()
	for j, v := range w.samples {
		if len(v) == 0 {
			continue
		}
		slices.Sort(v)
		t.Logf("round=%d sec=%.2f kind=%s count=%d p95_us=%d p99_us=%d", i, w.elapsed.Seconds(), []string{"plain", "stream", "first", "settle", "log"}[j], len(v), v[(len(v)*95+99)/100-1].Microseconds(), v[(len(v)*99+99)/100-1].Microseconds())
	}
}
