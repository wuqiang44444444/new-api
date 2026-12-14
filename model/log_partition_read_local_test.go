//go:build reportbench

package model

import (
	"context"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Capture the application's own log queries and inspect executed scan nodes.
// Neither query text nor customer data belongs in the test output.
func TestLocalLogPartitionReads(t *testing.T) {
	dsn := os.Getenv("TEST_LOG_MONTH_READ_DSN")
	if dsn == "" {
		t.Skip("requires the read-only local partitioned snapshot")
	}
	cfg, err := pgx.ParseConfig(dsn)
	require.True(t, err == nil && cfg.RuntimeParams["default_transaction_read_only"] == "on")
	db, err := gorm.Open(postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true}), &gorm.Config{Logger: logger.Discard})
	require.True(t, err == nil)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	oldDB, oldLogs := DB, LOG_DB
	oldKind, oldLogKind := common.MainDatabaseType(), common.LogDatabaseType()
	DB, LOG_DB = db, db
	common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)
	t.Cleanup(func() { DB, LOG_DB = oldDB, oldLogs; common.SetDatabaseTypes(oldKind, oldLogKind) })
	ctx := t.Context()
	edge := time.Date(2026, 12, 1, 0, 0, 0, 0, UsageAnalyticsZone())
	type statement struct {
		scope, sql string
		args       []any
	}
	var captured []statement
	scope := "nov_daily"
	record := func(q *gorm.DB) {
		stmt := q.Statement
		raw := stmt.SQL.String()
		if !q.DryRun && strings.HasPrefix(raw, "SELECT") && strings.Contains(raw, `FROM "logs"`) && !strings.Contains(raw, " AS rpm") {
			label := scope
			if strings.Contains(raw, "MAX(id)") {
				label = scope + "_max_id"
			}
			captured = append(captured, statement{label, raw, slices.Clone(stmt.Vars)})
		}
	}
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("observe_log_plan", record))
	require.NoError(t, db.Callback().Row().After("gorm:row").Register("observe_log_plan", record))
	_, err = comparisonLogUpperID(ctx, db, edge.AddDate(0, 0, -1).Unix(), edge.Unix())
	require.NoError(t, err)
	scope = "nov_draft"
	_, err = comparisonLogUpperID(ctx, db, edge.AddDate(0, -1, 0).Unix(), edge.Unix())
	require.NoError(t, err)
	for _, sample := range []struct {
		name string
		day  int
	}{{"nov_early", 1}, {"nov_empty", 2}, {"nov_peak", 20}} {
		scope = sample.name
		start := time.Date(2026, 11, sample.day, 0, 0, 0, 0, UsageAnalyticsZone()).Unix()
		delta := int64(86400)
		if sample.day == 2 {
			delta = 60
		}
		_, err = logWindowUpperID(db, start, start+delta-1)
		require.NoError(t, err)
	}
	for _, window := range []struct {
		label       string
		from, until time.Time
	}{{"nov", edge.AddDate(0, 0, -1), edge}, {"dec", edge, edge.AddDate(0, 0, 1)}, {"both", edge.AddDate(0, 0, -1), edge.AddDate(0, 0, 1)}} {
		f := LogFilter{StartTimestamp: window.from.Unix(), EndTimestamp: window.until.Unix() - 1}
		scope = window.label + "_cursor"
		cursor, err := GetLogCursorPage(ctx, 0, f, "start", 1, 50, 0, common.RoleAdminUser)
		require.NoError(t, err)
		require.Len(t, cursor.Items, 50)
		scope = window.label + "_statistics"
		stats, err := GetLogRangeStatistics(ctx, 0, f, 0, true)
		require.NoError(t, err)
		require.Positive(t, stats.Total)
		scope = window.label + "_customer"
		require.NotEmpty(t, cursor.Items)
		user := cursor.Items[0].UserId
		require.Positive(t, user)
		personal, err := GetLogCursorPage(ctx, user, f, "start", 1, 10, 0, common.RoleCommonUser)
		require.NoError(t, err)
		require.NotEmpty(t, personal.DetailRefs)
		scope = window.label + "_detail"
		_, err = GetLogCursorDetail(ctx, user, personal.DetailRefs[0])
		require.NoError(t, err)
		scope = window.label + "_first"
		page, err := GetNumberedUsageLogPage(ctx, 0, f, "start", 1, 50, 0, common.RoleAdminUser)
		require.NoError(t, err)
		scope = window.label + "_second"
		next, err := GetNumberedUsageLogPage(ctx, 0, f, page.PageSnapshot, 2, 50, 0, common.RoleAdminUser)
		require.NoError(t, err)
		require.Len(t, next.Items, 50)
	}
	require.NotEmpty(t, captured)
	rel := regexp.MustCompile(`\bon (logs_month_([0-9]{6}|fallback)|logs_prior)\b`)
	seen := make(map[string]bool)
	for _, s := range captured {
		rows, err := pool.QueryContext(ctx, "EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF, BUFFERS ON, SUMMARY OFF) "+s.sql, s.args...)
		require.True(t, err == nil)
		var touched []string
		var filtered int64
		var buffers string
		for rows.Next() {
			var node string
			require.NoError(t, rows.Scan(&node))
			if _, n, ok := strings.Cut(node, "Buffers: "); ok && buffers == "" {
				buffers = n
			}
			if _, n, ok := strings.Cut(node, "Rows Removed by Filter: "); ok {
				v, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64)
				require.NoError(t, err)
				filtered += v
			}
			match := rel.FindStringSubmatch(node)
			if len(match) > 1 && !strings.Contains(node, "never executed") && !slices.Contains(touched, match[1]) {
				touched = append(touched, match[1])
			}
		}
		require.NoError(t, rows.Err())
		require.NoError(t, rows.Close())
		require.NotContains(t, touched, "logs_prior")
		require.NotEmpty(t, touched)
		seen[s.scope] = true
		t.Logf("scope=%s partitions=%v filtered=%d %s", s.scope, touched, filtered, buffers)
		if s.scope == "both_statistics" || s.scope == "both_first_max_id" {
			require.ElementsMatch(t, []string{"logs_month_202611", "logs_month_202612"}, touched)
		}
		if strings.HasPrefix(s.scope, "nov_") {
			require.Equal(t, []string{"logs_month_202611"}, touched)
		}
		if strings.HasPrefix(s.scope, "dec_") {
			require.Equal(t, []string{"logs_month_202612"}, touched)
		}
	}
	for _, name := range []string{"nov_daily_max_id", "nov_draft_max_id", "nov_early_max_id", "nov_peak_max_id", "nov_empty_max_id"} {
		require.True(t, seen[name], "missing %s", name)
	}
	for _, month := range []string{"nov", "dec", "both"} {
		for _, kind := range []string{"cursor", "statistics", "customer", "detail", "first", "first_max_id", "second"} {
			require.True(t, seen[month+"_"+kind], "missing %s %s query", month, kind)
		}
	}
}

// Run the same two scopes used by day comparisons and pinned exports. Only
// report physical relations, never IDs or plans containing customer data.
func TestLocalBillingPartitionReads(t *testing.T) {
	dsn := os.Getenv("TEST_LOG_MONTH_READ_DSN")
	if dsn == "" {
		t.Skip("requires a read-only local snapshot")
	}
	cfg, err := pgx.ParseConfig(dsn)
	require.True(t, err == nil && cfg.RuntimeParams["default_transaction_read_only"] == "on" && cfg.Host == "127.0.0.1" && cfg.Database == "yuan_gateway_dev_cn")
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	require.True(t, err == nil)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	partitioned, err := managedBillingParent(db)
	require.NoError(t, err)
	require.True(t, partitioned)
	pool.SetMaxOpenConns(1)
	oldDB := DB
	DB = db
	t.Cleanup(func() { DB = oldDB })
	var calendarSQL string
	var calendarArgs []any
	observe := func(q *gorm.DB) {
		if !q.DryRun && strings.Contains(q.Statement.SQL.String(), "billing_report_lines") {
			calendarSQL, calendarArgs = q.Statement.SQL.String(), slices.Clone(q.Statement.Vars)
		}
	}
	require.NoError(t, db.Callback().Row().After("gorm:row").Register("observe_calendar", observe))
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("observe_calendar", observe))
	relation := regexp.MustCompile(`\bon (billing_lines_\d{6}|billing_report_lines_prior|billing_report_lines)\b`)
	for _, date := range []string{"2026-11-30", "2026-12-01"} {
		day, err := time.ParseInLocation(time.DateOnly, date, UsageAnalyticsZone())
		require.NoError(t, err)
		var head billingReportHead
		require.NoError(t, db.Where("start=?", day.Unix()).Take(&head).Error)
		for kind, q := range map[string]*gorm.DB{"day": billingLinesForDay(db, head.Start), "export": billingLinesForGeneration(db, head.Generation)} {
			sql := db.ToSQL(func(*gorm.DB) *gorm.DB {
				return q.Session(&gorm.Session{DryRun: true}).Where("generation=?", head.Generation).Order("source_id").Limit(128).Find(&[]billingReportLine{})
			})
			var plan []string
			require.NoError(t, db.Raw("EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF) "+sql).Scan(&plan).Error)
			var touched []string
			for _, line := range plan {
				if match := relation.FindStringSubmatch(line); len(match) > 1 && !strings.Contains(line, "never executed") && !slices.Contains(touched, match[1]) {
					touched = append(touched, match[1])
				}
			}
			require.Equal(t, []string{"billing_lines_" + day.Format("200601")}, touched)
			t.Log(date, kind, touched)
		}

		// The calendar uses the whole month's published manifest, unlike a
		// single-day detail page. Exercise the actual query with bound values.
		var user int
		require.NoError(t, billingLinesForDay(db, head.Start).Model(&billingReportLine{}).
			Where("generation = ? AND user_id > 0 AND fund_group <> ''", head.Generation).
			Order("source_id").Limit(1).Pluck("user_id", &user).Error)
		require.Positive(t, user)
		month := time.Date(day.Year(), day.Month(), 1, 0, 0, 0, 0, day.Location())
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		_, report, err := ResolveBillingReport(ctx, month.Unix(), month.AddDate(0, 1, 0).Unix()-1, "")
		require.NoError(t, err)
		calendarSQL = ""
		days, err := report.CustomerStatementDetailExportDays(ctx, user)
		require.NoError(t, err)
		require.True(t, slices.ContainsFunc(days, func(d CustomerStatementDetailExportDay) bool { return d.Date == date }))
		require.NotEmpty(t, calendarSQL)
		rows, err := pool.QueryContext(ctx, "EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF) "+calendarSQL, calendarArgs...)
		require.NoError(t, err)
		var touched []string
		for rows.Next() {
			var node string
			require.NoError(t, rows.Scan(&node))
			if m := relation.FindStringSubmatch(node); len(m) > 1 && !strings.Contains(node, "never executed") && !slices.Contains(touched, m[1]) {
				touched = append(touched, m[1])
			}
		}
		require.NoError(t, rows.Err())
		require.NoError(t, rows.Close())
		require.Equal(t, []string{"billing_lines_" + day.Format("200601")}, touched)
		t.Log(date, "export calendar", touched)
	}
}
