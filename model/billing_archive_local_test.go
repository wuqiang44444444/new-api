//go:build reportbench

package model

import (
	"database/sql"
	"os"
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

// Opt-in snapshot check. Never persist a copy of real customer details.
func TestBillingLocalDetailRoundTrip(t *testing.T) {
	dsn := os.Getenv("TEST_BILLING_COMPARISON_DSN")
	if dsn == "" {
		t.Skip("requires local cn snapshot")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	require.True(t, err == nil)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	tx := db.WithContext(t.Context()).Begin(&sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	c, err := newBillingDetailCodec()
	require.NoError(t, err)
	defer c.close()
	from := time.Date(2026, 11, 30, 0, 0, 0, 0, UsageAnalyticsZone()).Unix()
	var lines []billingReportLine
	require.NoError(t, tx.Table("billing_report_lines AS l").Select("l.*").Joins("JOIN billing_report_heads AS h ON h.generation=l.generation").Where("h.start>=? AND h.start<?", from, from+2*billingReportDaySeconds).Order("l.source_id").Limit(500).Find(&lines).Error)
	require.Len(t, lines, 389)
	var raw, encoded int
	var decode time.Duration
	for _, line := range lines {
		row, err := c.encode(line)
		require.NoError(t, err)
		raw += row.Size
		encoded += len(row.Payload)
		start := time.Now()
		restored, err := c.decode(row)
		decode += time.Since(start)
		require.NoError(t, err)
		require.True(t, restored == line)
	}
	t.Logf("verified=%d serialized=%d payload=%d decode=%s", len(lines), raw, encoded, decode)
}

// Replay the two actual month-boundary days using only event identity, time,
// type and quota. No customer, provider, credential or request fields leave
// the read-only source. All writes belong to the disposable test application.
func TestLocalMonthRouting(t *testing.T) {
	dsn := os.Getenv("TEST_BILLING_COMPARISON_DSN")
	if dsn == "" || os.Getenv("TEST_BILLING_REPORT_DSN") == "" {
		t.Skip("needs a read-only cn snapshot and an isolated PostgreSQL fixture")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	require.True(t, err == nil)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	from := time.Date(2026, 11, 30, 0, 0, 0, 0, UsageAnalyticsZone())
	boundary := from.AddDate(0, 0, 1)
	var sample []Log
	err = db.WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		return tx.Select("id", "created_at", "type", "quota").Where("created_at >= ? AND created_at < ?", from.Unix(), boundary.AddDate(0, 0, 1).Unix()).Order("id").Limit(10001).Find(&sample).Error
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	require.NoError(t, err)
	require.NotEmpty(t, sample)
	require.Less(t, len(sample), 10001)
	// Refuse shared ports and application databases before the test helper
	// runs any migrations or fixture setup.
	origin, err := pgx.ParseConfig(dsn)
	require.True(t, err == nil)
	isolated, err := pgx.ParseConfig(os.Getenv("TEST_BILLING_REPORT_DSN"))
	require.True(t, err == nil)
	require.True(t, origin.Host == "127.0.0.1" && origin.Database == "yuan_gateway_dev_cn" && isolated.Host == "127.0.0.1" && isolated.Port != origin.Port && isolated.Database == "postgres" && len(isolated.Fallbacks) == 0, "requires isolated local PostgreSQL server")
	target, _, _ := setupBillingReportTest(t)
	require.Equal(t, "postgres", target.Dialector.Name())
	tx := target.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, tx.CreateInBatches(sample, 100).Error)
	first := from.AddDate(0, 0, 1-from.Day())
	require.NoError(t, prepareLogMonthCandidate(t.Context(), tx, first, 4))
	require.NoError(t, copyLogMonth(t.Context(), tx, first.Unix()))
	require.NoError(t, copyLogMonth(t.Context(), tx, boundary.Unix()))
	require.NoError(t, verifyLogMonthCandidate(t.Context(), tx))
	var total int64
	for _, month := range []time.Time{first, boundary} {
		var count int64
		require.NoError(t, tx.Table("logs_month_"+month.Format("200601")).Count(&count).Error)
		require.Positive(t, count)
		total += count
		var plan []string
		require.NoError(t, tx.Raw("EXPLAIN (COSTS OFF) SELECT id FROM logs_month_candidate WHERE created_at >= ? AND created_at < ?", month.Unix(), month.AddDate(0, 1, 0).Unix()).Scan(&plan).Error)
		scans := strings.Join(plan, " ")
		require.Contains(t, scans, "logs_month_"+month.Format("200601"))
		require.NotContains(t, scans, "logs_month_fallback")
		for _, other := range []time.Time{first, boundary, boundary.AddDate(0, 1, 0), boundary.AddDate(0, 2, 0)} {
			if !other.Equal(month) {
				require.NotContains(t, scans, "logs_month_"+other.Format("200601"))
			}
		}
		t.Logf("pruned_month=%s rows=%d", month.Format("200601"), count)
	}
	require.EqualValues(t, len(sample), total)
}

// Check each published customer-day against independent aggregates of the
// original settlement events, including missing and extra summary rows.
func TestBillingLocalCustomerDayTotals(t *testing.T) {
	dsn := os.Getenv("TEST_BILLING_COMPARISON_DSN")
	if dsn == "" {
		t.Skip("requires local cn snapshot")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	require.True(t, err == nil)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	from := time.Date(2026, 11, 1, 0, 0, 0, 0, UsageAnalyticsZone())
	var checked, missing, extra, changed int
	var gross, refunded, net int64
	err = db.WithContext(t.Context()).Transaction(func(tx *gorm.DB) error {
		for start := from.Unix(); start < from.AddDate(0, 0, 31).Unix(); start += billingReportDaySeconds {
			var head billingReportHead
			if err := tx.Where("start = ?", start).Take(&head).Error; err != nil {
				return err
			}
			var amounts []struct {
				UserID            int
				Charged, Returned int64
			}
			if err := customerSettlementLogs(tx.Model(&Log{})).
				Where("created_at >= ? AND created_at < ? AND user_id > 0 AND type IN ?", start, start+billingReportDaySeconds, []int{LogTypeConsume, LogTypeRefund}).
				Select("user_id, SUM(CASE WHEN type=? THEN quota ELSE 0 END) AS charged, SUM(CASE WHEN type=? THEN quota ELSE 0 END) AS returned", LogTypeConsume, LogTypeRefund).
				Group("user_id").Scan(&amounts).Error; err != nil {
				return err
			}
			var rows []billingReportCustomerDay
			if err := tx.Select("user_id, summary").Where("generation = ?", head.Generation).Find(&rows).Error; err != nil {
				return err
			}
			byUser := make(map[int]BillingReconciliationUsage, len(rows))
			for _, row := range rows {
				var overview billingReportCustomerOverview
				if err := common.UnmarshalJsonStr(string(row.Summary), &overview); err != nil {
					return err
				}
				byUser[row.UserID] = overview.Price.Model.Usage
			}
			for _, amount := range amounts {
				usage, ok := byUser[amount.UserID]
				if !ok {
					missing++
					continue
				}
				delete(byUser, amount.UserID)
				finalizeBillingReconciliationUsage(&usage)
				if usage.GrossQuota != amount.Charged || usage.RefundQuota != amount.Returned || usage.NetQuota != amount.Charged-amount.Returned {
					changed++
				}
				checked++
				gross += usage.GrossQuota
				refunded += usage.RefundQuota
				net += usage.NetQuota
			}
			extra += len(byUser)
		}
		return nil
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	require.NoError(t, err)
	t.Logf("totals=%d missing=%d extra=%d changed=%d gross=%d refunded=%d net=%d", checked, missing, extra, changed, gross, refunded, net)
	require.Positive(t, checked)
	require.Zero(t, missing+extra+changed)
}

// Run after the offline switch and before the gateway accepts new writes.
// The entire connection is read-only, including the two startup schema checks.
func TestBillingLocalPartitionedLogPages(t *testing.T) {
	dsn := os.Getenv("TEST_BILLING_COMPARISON_DSN")
	if dsn == "" {
		t.Skip("requires local partitioned snapshot")
	}
	cfg, err := pgx.ParseConfig(dsn)
	require.True(t, err == nil && cfg.RuntimeParams["default_transaction_read_only"] == "on")
	db, err := gorm.Open(postgresMigrationDialector{postgres.Dialector{Config: &postgres.Config{DSN: dsn, PreferSimpleProtocol: true}}}, &gorm.Config{Logger: logger.Discard})
	require.True(t, err == nil)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	oldDB, oldLogs := DB, LOG_DB
	oldKind, oldLogKind := common.MainDatabaseType(), common.LogDatabaseType()
	DB, LOG_DB = db, db
	common.SetDatabaseTypes(common.DatabaseTypePostgreSQL, common.DatabaseTypePostgreSQL)
	t.Cleanup(func() { DB, LOG_DB = oldDB, oldLogs; common.SetDatabaseTypes(oldKind, oldLogKind) })
	managed, err := managedLogParent(db)
	require.NoError(t, err)
	require.True(t, managed)
	for range 2 {
		require.NoError(t, db.AutoMigrate(&Log{}))
		require.NoError(t, migrateBillingStatementLogIndex(db))
	}
	edge := time.Date(2026, 12, 1, 0, 0, 0, 0, UsageAnalyticsZone())
	for _, at := range []time.Time{edge.AddDate(0, -1, 0), edge} {
		var plan []string
		require.NoError(t, db.Raw("EXPLAIN (COSTS OFF) SELECT id FROM logs WHERE created_at>=? AND created_at<?", at.Unix(), at.AddDate(0, 1, 0).Unix()).Scan(&plan).Error)
		scans := strings.Join(plan, " ")
		name := "logs_month_" + at.Format("200601")
		require.True(t, strings.Contains(scans, name) && !strings.Contains(strings.ReplaceAll(scans, name, ""), "logs_month_"))
	}
	filter := LogFilter{StartTimestamp: edge.AddDate(0, 0, -1).Unix(), EndTimestamp: edge.AddDate(0, 0, 1).Unix() - 1}
	var prior []struct {
		ID        int
		CreatedAt int64
	}
	require.NoError(t, db.Table("logs_prior").Select("id, created_at").Where("created_at BETWEEN ? AND ?", filter.StartTimestamp, filter.EndTimestamp).Order("created_at DESC, id DESC").Find(&prior).Error)
	require.Len(t, prior, 560)
	token := "start"
	seen := 0
	for page := 1; page <= 6; page++ {
		result, err := GetNumberedUsageLogPage(t.Context(), 0, filter, token, page, 100, 0, common.RoleAdminUser)
		require.NoError(t, err)
		require.EqualValues(t, len(prior), result.Total)
		for _, row := range result.Items {
			require.True(t, seen < len(prior) && row.Id == prior[seen].ID && row.CreatedAt == prior[seen].CreatedAt)
			seen++
		}
		token = result.PageSnapshot
	}
	require.Len(t, prior, seen)
	t.Logf("startup_checks=2 pruned_months=2 pages=6 matched=%d", seen)
}
