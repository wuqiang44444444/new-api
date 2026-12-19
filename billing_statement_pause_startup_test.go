package main

import (
	"os"
	"os/exec"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

// Use fresh processes against the same SQLite database. InitResources reads
// .env and starts background workers, so never run it in the caller's cwd.
func TestGatewayStartsWithConsumption(t *testing.T) {
	if os.Getenv("TEST_GATEWAY_PAUSE_CHILD") != "" {
		t.Chdir(t.TempDir())
		t.Setenv("SQL_DSN", "")
		t.Setenv("LOG_SQL_DSN", "")
		t.Setenv("REDIS_CONN_STRING", "")
		t.Setenv("SQLITE_PATH", os.Getenv("TEST_GATEWAY_PAUSE_CHILD")+"/gateway.db")
		require.NoError(t, InitResources())
		require.False(t, model.BillingStatementsPaused())
		require.True(t, model.DB.Migrator().HasTable("consumption_details"))
		require.False(t, model.DB.Migrator().HasTable("billing_report_lines"))
		require.True(t, model.StatementTaskPaused(model.SystemTaskTypeLogCleanup))

		require.Nil(t, model.DB.Callback().Create().Get("billing_statement:created"))
		require.False(t, model.StatementTaskPaused(model.UsageReportTaskType))
		_, err := model.DeleteOldLogBatch(t.Context(), 1, 10)
		require.ErrorIs(t, err, model.ErrBillingStatementSourceIncomplete)
		return
	}
	dir := t.TempDir()
	bin, err := os.Executable()
	require.NoError(t, err)
	for range 2 {
		cmd := exec.CommandContext(t.Context(), bin, "-test.run=^TestGatewayStartsWithConsumption$")
		cmd.Dir = dir
		cmd.Env = []string{"TEST_GATEWAY_PAUSE_CHILD=" + dir, "HOME=" + dir}
		require.NoError(t, cmd.Run())
	}
}
