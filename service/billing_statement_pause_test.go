package service

import (
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The gateway latch is one-way. Isolate it from the other service tests.
func TestStatementPauseUsageLogCSV(t *testing.T) {
	if os.Getenv("TEST_PAUSED_USAGE_CSV") == "" {
		bin, err := os.Executable()
		require.NoError(t, err)
		cmd := exec.CommandContext(t.Context(), bin, "-test.run=^TestStatementPauseUsageLogCSV$")
		cmd.Dir = t.TempDir()
		cmd.Env = []string{"TEST_PAUSED_USAGE_CSV=1", "HOME=" + cmd.Dir}
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", output)
		return
	}
	model.PauseBillingStatements()
	store := setupCustomerExportServiceTest(t)
	original := model.Log{UserId: 42, TokenId: 5, ChannelId: 3, ModelName: "video", Type: model.LogTypeConsume, CreatedAt: 8000, Quota: 87}
	require.NoError(t, model.DB.Create(&original).Error)
	reference := fmt.Sprintf(`{"admin_info":{"original_preauth_log_id":%d}}`, original.Id)
	events := []model.Log{
		{UserId: 42, TokenId: 5, ChannelId: 3, ModelName: "video", Type: model.LogTypeConsume, CreatedAt: 9001, Quota: 100, RequestId: "usage-consume"},
		{UserId: 42, TokenId: 5, ChannelId: 3, ModelName: "video", Type: model.LogTypeRefund, CreatedAt: 9002, Quota: 87, RequestId: "usage-refund", Other: reference},
		{UserId: 42, TokenId: 5, ChannelId: 3, ModelName: "video", Type: model.LogTypeRefund, CreatedAt: 10000, Quota: 1, RequestId: "outside-period", Other: reference},
	}
	require.NoError(t, model.DB.Create(&events).Error)
	filters := model.CustomerExportFilters{FieldVersion: 1, StartTimestamp: 9000, EndTimestamp: 9100, Timezone: "Asia/Shanghai"}
	job, created, err := model.CreateCustomerExportJob(42, 42, model.CustomerExportJobTypeUsageLogs, filters)
	require.NoError(t, err)
	require.True(t, created)
	claimed, err := model.ClaimNextQueuedCustomerExportJob("pause-test", time.Now().Add(time.Minute).Unix(), 1800)
	require.NoError(t, err)
	require.NotNil(t, claimed)
	require.Equal(t, job.JobID, claimed.JobID)
	artifact, err := executeCustomerExportLogScan(t.Context(), claimed, filters, t.TempDir(), "pause-test", nil)
	require.NoError(t, err)
	require.Len(t, artifact.Files, 1)
	assert.EqualValues(t, 2, artifact.LineCount)
	content := string(store.uploaded[artifact.Files[0].ObjectKey])
	assert.Contains(t, content, "usage-consume")
	assert.Contains(t, content, "usage-refund")
	assert.NotContains(t, content, "outside-period")
	assert.NotContains(t, content, "original_preauth_log_id")
}
