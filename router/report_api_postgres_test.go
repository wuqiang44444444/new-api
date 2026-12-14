//go:build reportbench && !yuan_gateway_local_dev

package router

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Run in its own process with a new empty disposable PostgreSQL database.
// The workload uses the real relay, wallet, log writer and streaming decoder.
func TestReportAPIIsolation(t *testing.T) {
	dsn := os.Getenv("TEST_REPORT_API_DSN")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	cfg, err := pgx.ParseConfig(dsn)
	require.True(t, err == nil && cfg.Host == "127.0.0.1" && len(cfg.Fallbacks) == 0 && cfg.Database == "report_api_acceptance")
	billingMode := os.Getenv("REPORT_BENCH_BILLING")
	require.Contains(t, []string{"", "move", "read", "peak", "continuous", "recheck", "reclaim", "archive"}, billingMode)
	rolling := os.Getenv("REPORT_BENCH_MONTHS") == "1" || billingMode == "move" || billingMode == "archive"
	probe, err := gorm.Open(postgres.Open(dsn+"&application_name=log_month_observer"), &gorm.Config{Logger: logger.Discard})
	require.True(t, err == nil)
	var empty bool
	require.NoError(t, probe.Raw("SELECT current_database() = 'report_api_acceptance' AND NOT EXISTS (SELECT FROM pg_tables WHERE schemaname = 'public')").Scan(&empty).Error)
	require.True(t, empty)
	p, err := probe.DB()
	require.NoError(t, err)
	defer p.Close()
	t.Setenv("SQL_DSN", dsn+"&application_name=relay_fixture")
	t.Setenv("LOG_SQL_DSN", "")
	common.IsMasterNode = true
	common.MemoryCacheEnabled = false
	common.RedisEnabled = false
	common.LogConsumeEnabled = true
	common.BatchUpdateEnabled = false
	constant.StreamingTimeout = 30
	common.OptionMap = make(map[string]string)
	gin.SetMode(gin.TestMode)
	require.NoError(t, model.InitDB())
	require.NoError(t, model.InitLogDB())
	require.NoError(t, model.UpdateRequestPolicyOptions(map[string]string{model.RequireAPIKeyContractOption: "false"}))
	service.InitHttpClient()
	require.NoError(t, i18n.Init())
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-4o-mini":1}`))
	// Same nominal TPM at two distinct rates of wallet/log transactions.
	traffic := reportTraffic{input: 2, output: 1, rps: 40}
	if profile := os.Getenv("REPORT_BENCH_PROFILE"); profile != "" {
		require.Equal(t, "continuous", billingMode)
		switch profile {
		case "40x4096":
			traffic = reportTraffic{3584, 512, 40}
		case "8x20480":
			traffic = reportTraffic{19968, 512, 8}
		case "8x4096":
			traffic = reportTraffic{3584, 512, 8}
		default:
			t.Fatal("unknown REPORT_BENCH_PROFILE")
		}
	}
	upstream := httptest.NewServer(traffic)
	defer upstream.Close()
	db := model.DB
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	user := model.User{Username: "api-bench", Group: "default", Status: common.UserStatusEnabled, Quota: 1000000000}
	require.NoError(t, db.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: common.GetUUID(), Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true, Group: "default"}
	require.NoError(t, db.Create(&token).Error)
	channel := model.Channel{Type: constant.ChannelTypeOpenAI, Name: "local-report-api", Key: "fixture", Status: common.ChannelStatusEnabled, Models: "gpt-4o-mini", Group: "default", BaseURL: &upstream.URL}
	require.NoError(t, channel.Insert())
	now := time.Now().In(model.UsageAnalyticsZone())
	day := model.BenchmarkComparisonDay(now)
	if billingMode == "archive" {
		day = time.Date(now.Year(), now.Month()-5, 1, 0, 0, 0, 0, now.Location()).Unix()
		t.Setenv("MONTH_ARCHIVE_PATH", t.TempDir()+"/history.sqlite")
	}
	// Same number of events as the November 21 CN day, without any customer payload.
	history := int64(145665)
	continuous := billingMode == "continuous"
	peak := billingMode == "peak" || continuous
	if peak {
		history = 1574210
		billingMode = "read"
	}
	require.NoError(t, db.Exec(`INSERT INTO logs (user_id,channel_id,token_id,type,created_at,quota,model_name,request_id,other)
 SELECT ?,?,?,?,?::bigint+(i % 86400),100,'gpt-4o-mini','event-'||i,'{}' FROM generate_series(1,?) AS i`,
		user.Id, channel.Id, token.Id, model.LogTypeConsume, day, history).Error)
	if billingMode != "" || rolling || os.Getenv("REPORT_BENCH_PARTITION_LOGS") == "1" {
		pool.SetMaxIdleConns(1)
		require.NoError(t, model.MaintainLogMonths(t.Context(), db, "apply", func(string, any) {}))
		if peak {
			// Benchmark steady-state reads, not migration of an existing heap.
			require.NoError(t, model.MaintainBillingMonths(t.Context(), db, "apply", func(string, any) {}))
			require.NoError(t, model.MaintainBillingMonths(t.Context(), db, "verify", func(string, any) {}))
		}
		pool.SetMaxIdleConns(100)
	}
	require.NoError(t, db.Create(&model.SystemTaskLock{Type: model.UsageReportTaskType, TaskID: "build", LockedBy: "runner", LockedUntil: time.Now().Add(10 * time.Minute).Unix()}).Error)
	require.NoError(t, model.BuildBillingReportDay(t.Context(), day, "build", "runner", nil, service.BenchmarkBillingExplanation))
	if billingMode == "archive" {
		require.NoError(t, model.BenchmarkArchiveSetup(t.Context(), day))
	}
	if !peak && (billingMode == "recheck" || billingMode == "read" || billingMode == "reclaim" || billingMode == "archive") {
		require.NoError(t, model.MaintainBillingMonths(t.Context(), db, "apply", func(string, any) {}))
		require.NoError(t, model.MaintainBillingMonths(t.Context(), db, "verify", func(string, any) {}))
	}
	// Stabilize statistics after bulk fixture creation, before either arm.
	for _, table := range []string{"logs", "billing_report_lines"} {
		require.NoError(t, db.Exec("VACUUM (ANALYZE) "+table).Error)
	}
	if billingMode == "reclaim" {
		measureBillingReclamation(t, db, history)
		return
	}
	// Finish the large synthetic seed's forced checkpoint before either
	// arm. Checkpoints caused by actual migration traffic still count.
	if billingMode == "move" || billingMode == "recheck" || billingMode == "read" || billingMode == "archive" {
		require.NoError(t, db.Exec("CHECKPOINT").Error)
	}
	t.Setenv("SQL_DSN", dsn+"&application_name=report_fixture")
	worker := service.BenchmarkBillingComparison
	var initial string
	recheck := billingMode == "recheck"
	if recheck || peak {
		require.NoError(t, db.Table("billing_report_heads").Where("start=?", day).Select("generation").Scan(&initial).Error)
		require.NotEmpty(t, initial)
	}
	if recheck {
		worker = func(ctx context.Context, started func()) (model.BillingComparisonOutcome, error) {
			return service.BenchmarkBillingDay(ctx, day, started)
		}
	} else {
		require.NoError(t, model.BenchmarkComparisonSetup(t.Context()))
		out, err := service.BenchmarkBillingComparison(t.Context(), func() {})
		// Bulk setup may still be under the real WAL pressure limit. Do not
		// measure until admission succeeds, with no open comparison snapshot.
		for n := 0; n < 3 && errors.Is(err, model.ErrDailyReportResourcePressure); n++ {
			t.Logf("round=setup pressure_retry=%d", n+1)
			require.False(t, model.BillingComparisonSnapshotActive())
			<-time.After(time.Second)
			out, err = service.BenchmarkBillingComparison(t.Context(), func() {})
		}
		require.NoError(t, err)
		require.Equal(t, model.ComparisonEmpty, out)

	}
	engine := gin.New()
	engine.Use(middleware.RequestId())
	SetRelayRouter(engine)
	var handlers sync.WaitGroup
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlers.Add(1)
		defer handlers.Done()
		engine.ServeHTTP(w, r)
	}))
	defer srv.Close()
	client := srv.Client()
	client.Timeout = 5 * time.Second
	send := func(stream bool) (time.Duration, time.Duration, error) {
		prompt := "hello"
		if traffic.output > 1 {
			prompt = strings.Repeat(" hello", traffic.input)
		}
		body := fmt.Sprintf(`{"model":"gpt-4o-mini","stream":%t,"messages":[{"role":"user","content":"%s"}]}`, stream, prompt)
		r, err := http.NewRequestWithContext(t.Context(), "POST", srv.URL+"/v1/chat/completions", strings.NewReader(body))
		if err != nil {
			return 0, 0, err
		}
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer sk-"+token.Key)
		start := time.Now()
		res, err := client.Do(r)
		if err != nil {
			return 0, 0, err
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			var response struct {
				Error struct {
					Code string
					Type string
				}
			}
			_ = common.DecodeJson(res.Body, &response)
			return 0, 0, fmt.Errorf("relay status %d error_code %s type %s", res.StatusCode, response.Error.Code, response.Error.Type)
		}
		var first time.Duration
		scan := bufio.NewScanner(res.Body)
		done := !stream
		for scan.Scan() {
			line := scan.Text()
			if strings.Contains(line, `"content":"answer"`) && first == 0 {
				first = time.Since(start)
			}
			if line == "data: [DONE]" {
				done = true
			}
		}
		if err := scan.Err(); err != nil {
			return 0, 0, err
		}
		if first == 0 || !done {
			return 0, 0, fmt.Errorf("missing response stream=%v content=%t done=%t", stream, first > 0, done)
		}
		return first, time.Since(start), nil
	}
	for i := 0; i < 8; i++ {
		_, _, err := send(i%2 == 0)
		require.NoError(t, err)
	}
	handlers.Wait()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if raw := os.Getenv("REPORT_BENCH_LIMIT"); raw != "" {
		limit, err := strconv.Atoi(raw)
		require.NoError(t, err)
		require.Contains(t, []int{25, 64, 128, 256}, limit)
		ctx = model.BenchmarkComparisonLimit(ctx, limit)
	}
	baseOps := common.CurrentReportForeground().Operations
	const burst = 12
	var trials [2][]relayMeasurements
	requests := 4 * 2 * reportAPIPairs()
	rounds := []bool{false, true, true, false}
	if continuous {
		require.False(t, rolling)
		trials, requests = measureContinuousReports(t, ctx, probe, send, &handlers, day, history, traffic.rps)
		rounds = nil
	}
	for round, on := range rounds {
		arm := 0
		if on {
			arm = 1
		}
		if rolling {
			var maintenance func() error
			future := time.Date(now.Year(), now.Month()+time.Month(round), 1, 0, 0, 0, 0, now.Location())
			if on && billingMode == "archive" {
				maintenance = func() error { return service.BenchmarkMonthArchive(ctx, day, []string{"", "logs", "billing"}[round]) }
			} else if on && billingMode == "move" {
				action := "apply"
				if round == 2 {
					action = "rollback"
				}
				maintenance = func() error {
					progress := func(phase string, v any) {
						if phase == "checked" {
							t.Logf("round=%d migration_progress=%v", round, v)
						}
						if phase == "all_columns_equal" {
							t.Logf("round=%d equal_rows=%v", round, v)
						}
					}
					if action == "apply" {
						return service.BenchmarkBillingMigration(ctx, progress)
					}
					background, err := gorm.Open(postgres.Open(os.Getenv("SQL_DSN")), &gorm.Config{Logger: logger.Discard})
					if err != nil {
						return err
					}
					conns, err := background.DB()
					if err != nil {
						return err
					}
					defer conns.Close()
					return model.MaintainBillingMonths(ctx, background, action, progress)
				}
			} else if on {
				before, err := model.InspectLogMonthCoverage(ctx, probe, future)
				require.NoError(t, err)
				require.Len(t, before.Missing, 1)
				maintenance = func() error {
					after, err := service.BenchmarkLogMonthPrebuild(ctx, future)
					if err != nil {
						return err
					}
					if !after.Managed || after.Fallback || len(after.Missing) > 0 {
						return errors.New("coverage incomplete")
					}
					return nil
				}
			}
			trials[arm] = append(trials[arm], measureReportRelay(t, probe, round, on, send, &handlers, maintenance))
			continue
		}
		if round == 1 {
			// Inject only a counter signal. Actual concurrent clients still
			// have to settle and write their logs successfully.
			pressure := make(chan time.Time, 1)
			done := make(chan error, 1)
			go func() {
				injected := false
				for attempt := 0; ; attempt++ {
					out, err := worker(ctx, func() {
						injected = true
						pressure <- time.Now()
						common.BeginReportForeground(common.ReportForegroundLog).Finish(true)
					})
					if out != "" {
						err = errors.New("partial evidence committed")
					}
					if injected || attempt == 2 || !errors.Is(err, model.ErrDailyReportResourcePressure) {
						done <- err
						return
					}
					t.Logf("round=%d pressure_injection_deferred=%d", round, attempt+1)
					<-time.After(time.Second)
				}
			}()
			var start time.Time
			select {
			case start = <-pressure:
			case err := <-done:
				t.Logf("round=%d worker_start_error=%T pressure=%t", round, err, errors.Is(err, model.ErrDailyReportResourcePressure))
				require.NoError(t, err)
				t.Fatal("worker did not start")
			}
			replies := make(chan error, burst)
			for i := 0; i < burst; i++ {
				go func() { _, _, err := send(i%2 == 0); replies <- err }()
			}
			require.ErrorIs(t, <-done, model.ErrDailyReportResourcePressure)
			var outstanding int64
			require.NoError(t, probe.Raw("SELECT count(*) FROM pg_stat_activity WHERE application_name='report_fixture' AND xact_start IS NOT NULL").Scan(&outstanding).Error)
			require.Zero(t, outstanding)
			require.False(t, model.BillingComparisonSnapshotActive())
			elapsed := time.Since(start)
			t.Logf("pressure exit_ms=%d open_transactions=%d", elapsed.Milliseconds(), outstanding)
			require.LessOrEqual(t, elapsed, 2*time.Second)
			for i := 0; i < burst; i++ {
				require.NoError(t, <-replies)
			}
			handlers.Wait()
			// Wait for the next admission sample outside the old snapshot.
			<-time.After(time.Second)
		}
		ready, done := make(chan struct{}), make(chan error, 1)
		if on {
			go func() {
				var stats model.BillingComparisonMetrics
				started := time.Now()
				var out model.BillingComparisonOutcome
				var err error
				begun := false
				for attempt := 0; attempt < 3; attempt++ {
					out, err = worker(model.WithBillingComparisonMetrics(ctx, &stats), func() { begun = true; close(ready) })
					if begun || !errors.Is(err, model.ErrDailyReportResourcePressure) {
						break
					}
					t.Logf("round=%d admission_deferred=%d", round, attempt+1)
					<-time.After(time.Second)
				}
				t.Logf("round=%d comparison_ms=%d detail_batches=%d detail_rows=%d detail_read_us=%d guard_rows=%d pressure=%t error_type=%T", round, time.Since(started).Milliseconds(), stats.DetailBatches, stats.DetailRows, stats.DetailReadUS, stats.GuardRows, errors.Is(err, model.ErrDailyReportResourcePressure), err)
				if err == nil && out != model.ComparisonSaved {
					err = errors.New("comparison incomplete")
				}
				done <- err
			}()
			select {
			case <-ready:
			case err := <-done:
				t.Logf("round=%d worker_start_error=%T pressure=%t", round, err, errors.Is(err, model.ErrDailyReportResourcePressure))
				require.NoError(t, err)
				t.Fatal("worker did not start")
			}
		}
		require.Equal(t, on, model.BillingComparisonSnapshotActive(), "comparison activity at start of measurement")
		trials[arm] = append(trials[arm], measureReportRelay(t, probe, round, on, send, &handlers, nil))
		if on && !model.BillingComparisonSnapshotActive() {
			err := <-done
			t.Fatalf("comparison snapshot ended early (pressure=%t, deadline=%t, failed=%t)", errors.Is(err, model.ErrDailyReportResourcePressure), errors.Is(err, context.DeadlineExceeded), err != nil)
		}
		require.Equal(t, on, model.BillingComparisonSnapshotActive(), "comparison activity at end of measurement")
		if on {
			select {
			case err := <-done:
				require.NoError(t, err)
				t.Fatal("worker finished before measurement")
			default:
				err := <-done
				// If a later pressure sample interrupted a peak run, validate
				// recovery from scratch. Never pool partial snapshot evidence.
				if peak && errors.Is(err, model.ErrDailyReportResourcePressure) {
					require.False(t, model.BillingComparisonSnapshotActive())
					var saved int64
					require.NoError(t, db.Table("billing_report_observations").Where("start=?", day).Count(&saved).Error)
					require.EqualValues(t, round-1, saved)
					// Let the next admission sample replace the one that
					// interrupted the worker, as in the injection trial.
					<-time.After(time.Second)
					var retry model.BillingComparisonMetrics
					started := time.Now()
					out, retryErr := worker(model.WithBillingComparisonMetrics(ctx, &retry), func() {})
					t.Logf("round=%d recovery_ms=%d detail_rows=%d guard_rows=%d error_type=%T", round, time.Since(started).Milliseconds(), retry.DetailRows, retry.GuardRows, retryErr)
					require.NoError(t, retryErr)
					require.Equal(t, model.ComparisonSaved, out)
				} else {
					require.NoError(t, err)
				}
			}
			if recheck {
				var n int64
				require.NoError(t, db.Table("billing_report_heads").Where("generation=? AND start=? AND checked_at>0", initial, day).Count(&n).Error)
				require.EqualValues(t, 1, n)
				require.NoError(t, db.Table("billing_report_generations").Count(&n).Error)
				require.EqualValues(t, 1, n)
				require.NoError(t, db.Table("billing_report_lines").Count(&n).Error)
				require.EqualValues(t, history, n)
				continue
			}
			if !peak {
				var entries []struct {
					Evidence   model.BillingStatementJSON
					Unresolved bool
				}
				require.NoError(t, db.Table("billing_report_observations").Where("start = ?", day).Order("attempt").Find(&entries).Error)
				require.Len(t, entries, round)
				var v model.BillingDayComparison
				require.NoError(t, common.Unmarshal([]byte(entries[round-1].Evidence), &v))
				require.False(t, entries[round-1].Unresolved)
				require.True(t, v.Rows == history && v.Previous != "" && !v.ConflictingOwners && !v.Incomplete && len(v.ByUser) == 1 && v.ByUser[user.Id] != nil && validFixtureDay(v.ByUser[user.Id], history))
			}
		}
	}
	if peak {
		// Rechecking evidence must never mint or publish another generation.
		var n int64
		require.NoError(t, db.Table("billing_report_heads").Where("start=? AND generation=?", day, initial).Count(&n).Error)
		require.EqualValues(t, 1, n)
		require.NoError(t, db.Table("billing_report_generations").Count(&n).Error)
		require.EqualValues(t, 1, n)
		require.NoError(t, db.Table("billing_report_lines").Where("generation=?", initial).Count(&n).Error)
		require.Equal(t, history, n)
		require.NoError(t, db.Table("daily_report_stages").Count(&n).Error)
		require.Zero(t, n)
		var entries []struct {
			Phase, Previous string
			Rows            int64
			Unresolved      bool
			Evidence        model.BillingStatementJSON
		}
		require.NoError(t, db.Table("billing_report_observations").Where("start=?", day).Order("attempt").Find(&entries).Error)
		require.Len(t, entries, 2)
		for i, entry := range entries {
			require.Equal(t, []string{"initial", "review"}[i], entry.Phase)
			require.Equal(t, history, entry.Rows)
			require.Equal(t, initial, entry.Previous)
			require.False(t, entry.Unresolved)
			var v model.BillingDayComparison
			require.NoError(t, common.Unmarshal([]byte(entry.Evidence), &v))
			require.True(t, v.Rows == history && v.Previous == initial && !v.ConflictingOwners && !v.Incomplete && len(v.ByUser) == 1 && v.ByUser[user.Id] != nil && validFixtureDay(v.ByUser[user.Id], history))
		}
	}
	var guards int64
	require.NoError(t, db.Table("billing_review_guards").Where("start = ? AND user_id = ?", day, user.Id).Count(&guards).Error)
	extra := burst
	if continuous {
		extra = 0
	}
	if rolling {
		extra = 0
		require.Zero(t, guards)
	} else if recheck {
		require.Zero(t, guards)
	} else {
		require.EqualValues(t, 1, guards)
	}
	finalOps := common.CurrentReportForeground().Operations
	for _, op := range []common.ReportForegroundOperation{common.ReportForegroundRequest, common.ReportForegroundSettlement, common.ReportForegroundLog} {
		expected := baseOps[op].Failed
		if !rolling && !continuous && op == common.ReportForegroundLog {
			expected++
		} // One injected signal.
		require.Equal(t, expected, finalOps[op].Failed)
	}
	charge := int64(traffic.input + 4*traffic.output)
	var totals struct{ N, IDs, Charge, Wrong int64 }
	require.NoError(t, db.Model(&model.Log{}).Where("created_at >= ? AND type = ?", day+86400, model.LogTypeConsume).Select("count(*) AS n, count(distinct request_id) AS ids, sum(quota) AS charge, count(*) FILTER (WHERE quota IS DISTINCT FROM ? OR prompt_tokens IS DISTINCT FROM ? OR completion_tokens IS DISTINCT FROM ? OR user_id IS DISTINCT FROM ? OR token_id IS DISTINCT FROM ? OR request_id = '') AS wrong", charge, traffic.input, traffic.output, user.Id, token.Id).Scan(&totals).Error)
	require.EqualValues(t, 8+extra+requests, totals.N)
	require.Equal(t, totals.N, totals.IDs)
	require.Zero(t, totals.Wrong)
	require.Equal(t, totals.N*charge, totals.Charge)
	var after model.User
	require.NoError(t, db.First(&after, user.Id).Error)
	require.EqualValues(t, totals.Charge, user.Quota-after.Quota)
	require.EqualValues(t, totals.Charge, after.UsedQuota)
	t.Logf("reconciled=%d charge=%d", totals.N, totals.Charge)
	checkReportTrials(t, trials)
}

type reportTraffic struct{ input, output, rps int }

func (traffic reportTraffic) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Stream bool `json:"stream"`
	}
	if common.DecodeJson(r.Body, &req) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	// Fixed upstream service time for both arms, independent of gateway work.
	select {
	case <-r.Context().Done():
		return
	case <-time.After(35 * time.Millisecond):
	}
	usage := fmt.Sprintf(`"usage":{"prompt_tokens":%d,"completion_tokens":%d,"total_tokens":%d}`, traffic.input, traffic.output, traffic.input+traffic.output)
	if !req.Stream {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"chatcmpl-bench","object":"chat.completion","model":"gpt-4o-mini","choices":[{"index":0,"message":{"role":"assistant","content":"answer`+strings.Repeat(" answer", traffic.output-1)+`"},"finish_reason":"stop"}],`+usage+`}`)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	io.WriteString(w, ": heartbeat\n\n")
	for i := 0; i < traffic.output; i += 32 {
		piece := strings.Repeat(" answer", min(32, traffic.output-i))
		role := ""
		if i == 0 {
			role = `"role":"assistant",`
			piece = strings.TrimSpace(piece)
		} else {
			time.Sleep(25 * time.Millisecond)
		}
		fmt.Fprintf(w, "data: %s\n\n", `{"id":"chatcmpl-bench","model":"gpt-4o-mini","object":"chat.completion.chunk","choices":[{"index":0,"delta":{`+role+`"content":"`+piece+`"}}]}`)
		w.(http.Flusher).Flush()
	}
	for _, part := range []string{
		`{"id":"chatcmpl-bench","model":"gpt-4o-mini","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],` + usage + `}`,
		"[DONE]"} {
		fmt.Fprintf(w, "data: %s\n\n", part)
		w.(http.Flusher).Flush()
	}
}

func reportAPIPairs() int {
	// Cover both scheduled passes and pressure pauses with continuous traffic.
	if os.Getenv("REPORT_BENCH_BILLING") == "archive" {
		return 2800
	}
	if os.Getenv("REPORT_BENCH_BILLING") == "move" {
		return 2050
	}
	return 400
}

func measureReportRelay(t *testing.T, probe *gorm.DB, round int, on bool, send func(bool) (time.Duration, time.Duration, error), handlers *sync.WaitGroup, maintenance func() error) relayMeasurements {
	t.Helper()
	var mu sync.Mutex
	var settle, logWrite, plain, stream, first []time.Duration
	var started, finished time.Time
	var logAt, streamAt, settleAt, plainAt []time.Time
	record := func(op common.ReportForegroundOperation, d time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		switch op {
		case common.ReportForegroundSettlement:
			settle = append(settle, d)
			settleAt = append(settleAt, time.Now())
		case common.ReportForegroundLog:
			logWrite = append(logWrite, d)
			logAt = append(logAt, time.Now())
		}
	}
	common.ReportBenchSample.Store(&record)
	defer common.ReportBenchSample.Store(nil)
	pool, err := model.DB.DB()
	require.NoError(t, err)
	before := pool.Stats()
	health, err := model.InspectBillingDatabase(t.Context(), probe)
	require.NoError(t, err)
	failures := make(chan error, 3)
	stopSamples, sampled := make(chan struct{}), make(chan struct{})
	var samples, waits, blocked int
	var maxProbe time.Duration
	var gcBefore, gcAfter runtime.MemStats
	runtime.ReadMemStats(&gcBefore)
	go func() {
		defer close(sampled)
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopSamples:
				return
			case <-ticker.C:
				started := time.Now()
				links, err := reportBlockingSessions(t.Context(), probe)
				if err != nil {
					failures <- err
					return
				}
				maxProbe = max(maxProbe, time.Since(started))
				samples++
				if len(links) > 0 {
					waits++
				}
				for _, edge := range links {
					if edge.Waiter == "relay_fixture" && edge.Holder != "relay_fixture" {
						blocked++
					}
				}
			}
		}
	}()
	var maintainResult chan error
	trigger := make(chan struct{})
	if maintenance != nil {
		maintainResult = make(chan error, 1)
		go func() {
			select {
			case <-trigger:
				start := time.Now()
				started = start
				err := maintenance()
				finished = time.Now()
				t.Logf("round=%d maintenance_us=%d error_type=%T deferred=%t", round, time.Since(start).Microseconds(), err, errors.Is(err, model.ErrDailyReportResourcePressure))
				maintainResult <- err
			case <-t.Context().Done():
			}
		}()
	}
	triggerAt := reportAPIPairs() / 2
	if os.Getenv("REPORT_BENCH_BILLING") == "move" || os.Getenv("REPORT_BENCH_BILLING") == "archive" {
		triggerAt = reportAPIPairs() / 10
	}
	var wg sync.WaitGroup
	start := time.Now()
	for client := 0; client < 2; client++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < reportAPIPairs(); i++ {
				if i == triggerAt && client == 0 {
					close(trigger)
				}
				isStream := (i+client)%2 == 0
				f, d, err := send(isStream)
				if err != nil {
					failures <- err
					return
				}
				mu.Lock()
				if isStream {
					stream = append(stream, d)
					streamAt = append(streamAt, time.Now())
					first = append(first, f)
				} else {
					plain = append(plain, d)
					plainAt = append(plainAt, time.Now())
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	elapsed := time.Since(start)
	handlers.Wait()
	close(stopSamples)
	<-sampled
	close(failures)
	for err := range failures {
		require.NoError(t, err)
	}
	if maintenance != nil {
		select {
		case err := <-maintainResult:
			require.NoError(t, err)
		default:
			t.Fatal("maintenance did not finish during traffic")
		}
	}
	current, err := model.InspectBillingDatabase(t.Context(), probe)
	require.NoError(t, err)
	require.Equal(t, health.Deadlocks, current.Deadlocks)
	require.Zero(t, current.LockWaiters)
	runtime.ReadMemStats(&gcAfter)
	t.Logf("round=%d probes=%d lock_samples=%d blocked=%d max_probe_us=%d gc_count=%d gc_pause_us=%d", round, samples, waits, blocked, maxProbe.Microseconds(), gcAfter.NumGC-gcBefore.NumGC, (gcAfter.PauseTotalNs-gcBefore.PauseTotalNs)/1000)
	require.Zero(t, blocked)
	require.Positive(t, samples)
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, 2*reportAPIPairs(), len(settle), "settlements")
	require.Equal(t, 2*reportAPIPairs(), len(logWrite), "log writes")
	if maintenance != nil {
		for _, series := range []struct {
			name string
			at   []time.Time
			d    []time.Duration
		}{{"plain", plainAt, plain}, {"stream", streamAt, stream}, {"settle", settleAt, settle}, {"log", logAt, logWrite}} {
			var before, overlap, after []time.Duration
			for i, at := range series.at {
				d := series.d[i]
				switch {
				case at.Before(started):
					before = append(before, d)
				case at.Add(-d).After(finished):
					after = append(after, d)
				default:
					overlap = append(overlap, d)
				}
			}
			require.NotEmpty(t, overlap)
			require.NotEmpty(t, before)
			require.NotEmpty(t, after)
			slices.Sort(overlap)
			t.Logf("round=%d %s overlap=%d max_us_before=%d max_us_during=%d max_us_after=%d during_p95_us=%d", round, series.name, len(overlap), slices.Max(before).Microseconds(), slices.Max(overlap).Microseconds(), slices.Max(after).Microseconds(), overlap[(len(overlap)*95+99)/100-1].Microseconds())
		}
	}
	metrics := fmt.Sprintf("round=%d active=%t rps=%.3f pool_waits=%d", round, on, float64(2*reportAPIPairs())/elapsed.Seconds(), pool.Stats().WaitCount-before.WaitCount)
	for _, m := range []struct {
		name string
		d    []time.Duration
	}{{"plain", plain}, {"stream", stream}, {"first", first}, {"settle", settle}, {"log", logWrite}} {
		slices.Sort(m.d)
		metrics += fmt.Sprintf(" %s_p95_us=%d %s_p99_us=%d", m.name, m.d[(len(m.d)*95+99)/100-1].Microseconds(), m.name, m.d[(len(m.d)*99+99)/100-1].Microseconds())
	}
	t.Log(metrics)
	return relayMeasurements{elapsed, [5][]time.Duration{plain, stream, first, settle, logWrite}}
}

type relayMeasurements struct {
	elapsed time.Duration
	samples [5][]time.Duration
}

// Pool requests before computing quantiles. Never average percentiles.
func checkReportTrials(t *testing.T, trials [2][]relayMeasurements) {
	// Optional raw durations for pooling independent runs. No request data.
	if path := os.Getenv("REPORT_BENCH_TIMINGS"); path != "" {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		require.NoError(t, err)
		defer f.Close()
		for arm, rounds := range trials {
			for _, r := range rounds {
				row, err := common.Marshal([]any{arm, r.elapsed, r.samples})
				require.NoError(t, err)
				_, err = f.Write(append(row, '\n'))
				require.NoError(t, err)
			}
		}
	}
	off, on := trials[0], trials[1]
	rate := func(arm []relayMeasurements) float64 {
		var n int
		var elapsed time.Duration
		for _, r := range arm {
			n += len(r.samples[0]) + len(r.samples[1])
			elapsed += r.elapsed
		}
		return float64(n) / elapsed.Seconds()
	}
	rpsChange := 100 * (rate(on)/rate(off) - 1)
	t.Logf("pooled throughput=%+.2f%%", rpsChange)
	if rpsChange < -2 {
		t.Error("throughput below budget")
	}
	separate := os.Getenv("REPORT_BENCH_BILLING") == "archive" || os.Getenv("REPORT_BENCH_BILLING") == "move"
	if separate {
		for i, r := range on {
			change := 100 * (float64(off[0].elapsed+off[1].elapsed)/(2*float64(r.elapsed)) - 1)
			if change < -2 {
				t.Errorf("round=%d throughput below budget: %+.2f%%", i+1, change)
			}
		}
	}
	for i, name := range []string{"plain", "stream", "first", "settle", "log"} {
		pct := func(arm []relayMeasurements, q int) time.Duration {
			d := slices.Concat(arm[0].samples[i], arm[1].samples[i])
			slices.Sort(d)
			return d[(len(d)*q+99)/100-1]
		}
		for _, q := range []int{95, 99} {
			base, busy := pct(off, q), pct(on, q)
			if separate && name != "settle" {
				for j, r := range on {
					rows := r.samples[i]
					d := rows[(len(rows)*q+99)/100-1]
					change := 100 * (float64(d)/float64(base) - 1)
					if (q == 95 && change > 5) || (q == 99 && name != "first" && change > 10) {
						t.Errorf("round=%d %s P%d above budget: %+.2f%%", j+1, name, q, change)
					}
				}
			}
			change := 100 * (float64(busy)/float64(base) - 1)
			t.Logf("pooled %s_p%d_us=%d/%d change=%+.2f%%", name, q, base.Microseconds(), busy.Microseconds(), change)
			if name != "settle" && (q == 95 && change > 5 || q == 99 && name != "first" && change > 10) {
				t.Errorf("%s P%d above budget", name, q)
			}
		}
	}
}

func validFixtureDay(u *model.BillingDayDifference, rows int64) bool {
	return u.Digest != "" && u.Debits == rows && u.Gross == rows*100 && u.Refunds == 0 && u.MissingProjection == 0 && u.MissingSource == 0 && u.DeliveryGaps == 0 && u.UnreadableReference == 0 && u.Changed == 0 && !u.ArkPending
}

func reportBlockingSessions(ctx context.Context, probe *gorm.DB) ([]struct{ Waiter, Holder string }, error) {
	var links []struct{ Waiter, Holder string }
	err := probe.WithContext(ctx).Raw(`WITH sessions AS MATERIALIZED (
                  SELECT pid,application_name FROM pg_stat_activity WHERE datname=current_database()
                )
                SELECT a.application_name AS waiter,coalesce(b.application_name,'') AS holder
                FROM sessions a CROSS JOIN LATERAL unnest(pg_blocking_pids(a.pid)) AS p(pid)
                LEFT JOIN sessions b ON b.pid=p.pid`).Scan(&links).Error
	return links, err
}
