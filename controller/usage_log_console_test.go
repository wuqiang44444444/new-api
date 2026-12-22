package controller

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestUsageLogConsoleIndependentStatistics(t *testing.T) {
	settings := operation_setting.GetLogSetting()
	oldLimit := settings.MaxRangeDays
	settings.MaxRangeDays = 1
	t.Cleanup(func() { settings.MaxRangeDays = oldLimit })
	for _, tc := range []struct {
		kind, env string
		typ       common.DatabaseType
	}{
		{"sqlite", "", common.DatabaseTypeSQLite},
		{"postgres", "AUDIT_POSTGRES_DSN", common.DatabaseTypePostgreSQL},
		{"mysql", "AUDIT_MYSQL_DSN", common.DatabaseTypeMySQL},
		{"clickhouse", "AUDIT_CLICKHOUSE_DSN", common.DatabaseTypeClickHouse},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			dsn := os.Getenv(tc.env)
			if tc.env != "" && dsn == "" {
				t.Skip("requires isolated log database")
			}
			db, isolated := newAuditTestDatabase(t, tc.kind, dsn)
			if tc.kind == "clickhouse" {
				mainDB, _ := newAuditTestDatabase(t, "sqlite", "")
				useLogExportDatabases(t, mainDB, db, common.DatabaseTypeSQLite, tc.typ)
				priorMaster := common.IsMasterNode
				common.IsMasterNode = true
				t.Cleanup(func() { common.IsMasterNode = priorMaster })
				t.Setenv("LOG_SQL_DSN", isolated)
				require.NoError(t, model.InitLogDB())
				db = model.LOG_DB
				pool, err := db.DB()
				require.NoError(t, err)
				t.Cleanup(func() { _ = pool.Close() })
			} else {
				useLogExportDatabases(t, db, db, tc.typ, tc.typ)
				require.NoError(t, db.AutoMigrate(&model.Log{}))
			}
			now := time.Now().Unix()
			for _, row := range []model.Log{
				{UserId: 1, ChannelId: 3, ModelName: "demo", CreatedAt: now - 5, Type: model.LogTypeConsume, PromptTokens: 7, CompletionTokens: 5},
				{UserId: 2, ChannelId: 4, ModelName: "demo", CreatedAt: now - 5, Type: model.LogTypeConsume, PromptTokens: 10},
				{UserId: 1, ChannelId: 3, ModelName: "other", CreatedAt: now - 5, Type: model.LogTypeConsume, PromptTokens: 100},
				{UserId: 1, ModelName: "demo", CreatedAt: now - 500, Type: model.LogTypeConsume, Quota: 45},
				{UserId: 1, ModelName: "demo", CreatedAt: now - 500, Type: model.LogTypeRefund, Quota: 5},
				{UserId: 2, ModelName: "demo", CreatedAt: now - 500, Type: model.LogTypeConsume, Quota: 100},
				{UserId: 1, ModelName: "other", CreatedAt: now - 500, Type: model.LogTypeConsume, Quota: 200},
			} {
				require.NoError(t, db.Create(&row).Error)
			}

			reads := 0
			require.NoError(t, db.Callback().Row().After("gorm:row").Register("count_console_reads", func(q *gorm.DB) { reads++ }))
			dates := fmt.Sprintf("&resolved_log_range=true&start_timestamp=%d&end_timestamp=%d", now-600, now-400)
			self := callLogHandler(t, GetSelfUsageLogConsoleStatistics, 1, common.RoleCommonUser, "mode=rate&model_name=demo&channel=4"+dates)[0]
			require.Equal(t, true, self["success"])
			rate := self["data"].(map[string]any)
			assert.EqualValues(t, 1, rate["rpm"])
			assert.EqualValues(t, 12, rate["tpm"])
			assert.EqualValues(t, 60, rate["end_timestamp"].(float64)-rate["start_timestamp"].(float64))
			assert.NotContains(t, rate, "quota")
			assert.Equal(t, 1, reads)
			summary := callLogHandler(t, GetSelfUsageLogConsoleStatistics, 1, common.RoleCommonUser, "mode=summary&model_name=demo"+dates)[0]
			require.Equal(t, true, summary["success"])
			assert.Equal(t, map[string]any{"total": float64(2), "quota": float64(45)}, summary["data"])
			assert.Equal(t, 2, reads)
			admin := callLogHandler(t, GetAdminUsageLogConsoleStatistics, 3, common.RoleAdminUser, "mode=rate&model_name=demo&channel=4")[0]
			require.Equal(t, true, admin["success"])
			assert.EqualValues(t, 10, admin["data"].(map[string]any)["tpm"])
			for _, query := range []string{"mode=summary", "mode=unknown&range_count=true" + dates, "mode=summary&resolved_log_range=true&start_timestamp=0&end_timestamp=2000000000"} {
				assert.Equal(t, false, callLogHandler(t, GetSelfUsageLogConsoleStatistics, 1, common.RoleCommonUser, query)[0]["success"])
			}
			assert.Equal(t, false, callLogHandler(t, GetSelfUsageLogConsoleStatistics, 0, common.RoleCommonUser, "mode=rate")[0]["success"])
			assert.Equal(t, 3, reads)
			legacy := callLogHandler(t, GetSelfUsageLogConsoleStatistics, 1, common.RoleCommonUser, "range_count=true&model_name=demo"+dates)[0]
			require.Equal(t, true, legacy["success"])
			assert.Equal(t, map[string]any{"total": float64(2), "quota": float64(45), "rpm": float64(0), "tpm": float64(0)}, legacy["data"])
			assert.Equal(t, 5, reads)
		})
	}
}

func TestUsageLogConsoleStatisticsRedactDatabaseErrors(t *testing.T) {
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, db.Callback().Row().Before("gorm:row").Register("fail_console_aggregate", func(q *gorm.DB) {
		q.AddError(fmt.Errorf("internal_database_diagnostic"))
	}))
	for _, query := range []string{"mode=rate", "mode=summary&resolved_log_range=true&start_timestamp=10&end_timestamp=20"} {
		reply := callLogHandler(t, GetSelfUsageLogConsoleStatistics, 1, common.RoleCommonUser, query)[0]
		assert.Equal(t, false, reply["success"])
		assert.NotContains(t, reply["message"], "internal_database_diagnostic")
		assert.NotContains(t, reply, "data")
	}
}

func TestUsageLogConsoleStatisticsDeadlines(t *testing.T) {
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, db.AutoMigrate(&model.Log{}))
	var deadline time.Time
	require.NoError(t, db.Callback().Row().Before("gorm:row").Register("read_deadline", func(q *gorm.DB) {
		deadline, _ = q.Statement.Context.Deadline()
	}))
	for _, tc := range []struct {
		query  string
		budget time.Duration
	}{
		{"mode=summary&resolved_log_range=true&start_timestamp=100&end_timestamp=200", time.Minute},
		{"mode=rate", 3 * time.Second},
	} {
		start := time.Now()
		reply := callLogHandler(t, GetAdminUsageLogConsoleStatistics, 1, common.RoleAdminUser, tc.query)[0]
		require.Equal(t, true, reply["success"])
		assert.False(t, deadline.Before(start.Add(tc.budget)))
		assert.False(t, deadline.After(time.Now().Add(tc.budget)))
	}
}
