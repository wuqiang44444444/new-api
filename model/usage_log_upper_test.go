package model

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestUsageLogPostgresLatestSnapshot(t *testing.T) {
	dsn := os.Getenv("TEST_USAGE_LOG_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("requires dedicated empty PostgreSQL database")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	partitioned, err := consumptionPartitioned(db)
	require.NoError(t, err)
	if !partitioned {
		t.Skip("requires PostgreSQL partitioning")
	}
	require.False(t, db.Migrator().HasTable(&Log{}))
	require.NoError(t, db.AutoMigrate(&Log{}))
	now := time.Now().Unix()
	month := time.Unix(naturalMonthStartAt(now), 0).In(UsageAnalyticsZone())
	ctx := t.Context()
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		source, err := inspectLogMonthSource(tx)
		if err != nil {
			return err
		}
		return buildOfflineLogMonths(ctx, tx, logMonthRange{}, source.Indexes, func(string, any) {}, false)
	}))
	prior := LOG_DB
	LOG_DB = db
	defer func() { LOG_DB = prior }()

	// A late arrival in the previous month has the highest visible ID.
	edge := month.Unix()
	for _, stamp := range []int64{edge + 10, edge - 1} {
		require.NoError(t, db.Create(&Log{CreatedAt: stamp, UserId: 9}).Error)
	}
	observation := observeUsageLogRead("page")
	upper, err := usageLogPageUpperID(db, edge-30, edge+30, true, &observation)
	require.NoError(t, err)
	assert.EqualValues(t, 2, upper)
	require.NoError(t, db.Exec("TRUNCATE logs RESTART IDENTITY").Error)

	// Omit the time range to exercise the actual default-hour page path.
	for _, row := range []Log{
		{UserId: 7, CreatedAt: now - 15, RequestId: "first"},
		{UserId: 7, CreatedAt: now - 20, RequestId: "late"},
	} {
		require.NoError(t, db.Create(&row).Error)
	}
	windowAggregates := 0
	require.NoError(t, db.Callback().Row().After("gorm:row").Register("count_window_aggregates", func(q *gorm.DB) {
		if strings.Contains(strings.ToUpper(q.Statement.SQL.String()), "MAX(") {
			windowAggregates++
		}
	}))
	page, err := GetUsageLogPage(ctx, 7, LogFilter{}, "start", 1, 1, 0, common.RoleCommonUser, UsageLogTotalDeferred)
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	assert.Equal(t, "late", page.Items[0].RequestId)
	assert.Zero(t, windowAggregates, "a proven monthly maximum must avoid the full hour aggregate")
	// The highest ID now lies outside the hour. It cannot widen the next snapshot.
	outside := now + 600
	if outside >= month.AddDate(0, 1, 0).Unix() {
		outside = now - 7200
	}
	require.NoError(t, db.Exec("INSERT INTO logs (id,created_at,user_id) OVERRIDING SYSTEM VALUE VALUES (50,?,7)", outside).Error)
	frozen, err := GetUsageLogPage(ctx, 7, LogFilter{}, "start", 1, 1, 0, common.RoleCommonUser, UsageLogTotalDeferred)
	require.NoError(t, err)
	require.NoError(t, db.Create(&Log{UserId: 7, CreatedAt: now - 10, RequestId: "after"}).Error)
	for _, snapshot := range []string{page.PageSnapshot, frozen.PageSnapshot} {
		next, err := GetUsageLogPage(ctx, 7, LogFilter{}, snapshot, 2, 1, 0, common.RoleCommonUser, UsageLogTotalDeferred)
		require.NoError(t, err)
		require.Len(t, next.Items, 1)
		assert.Equal(t, "first", next.Items[0].RequestId)
		assert.False(t, next.HasMore)
	}
	assert.Equal(t, 1, windowAggregates, "only the out-of-window maximum needs the range aggregate")
}
