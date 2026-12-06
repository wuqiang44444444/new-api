package service

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBillingReportBacklogYieldsToSettlementPressureAndResumes(t *testing.T) {
	db := setupVersionServiceTestDB(t)
	require.NoError(t, model.MigrateDailyReports(db))
	require.NoError(t, db.AutoMigrate(&model.Token{}, &model.CustomerExportJob{}, &model.SystemTaskLock{}))
	now := time.Now()
	const initialQuota = 10000000
	user := model.User{Username: "cleanup-foreground", Quota: initialQuota}
	require.NoError(t, db.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "cleanup-fixture", RemainQuota: initialQuota}
	require.NoError(t, db.Create(&token).Error)

	// An active export pins the first retired report. The other generation
	// spans three batches and must drain even while that export is live.
	for _, id := range []string{"a-export", "b-abandoned"} {
		var retiredAt int64
		if id == "a-export" {
			retiredAt = now.AddDate(0, 0, -9).Unix()
		}
		require.NoError(t, db.Table("billing_report_generations").Create(map[string]any{
			"id": id, "published": id == "a-export", "retired_at": retiredAt,
			"created_at": now.AddDate(0, 0, -10).Unix(),
		}).Error)
	}
	require.NoError(t, db.Create(&model.CustomerExportJob{JobID: "pinned", Status: model.CustomerExportJobStatusRunning}).Error)
	require.NoError(t, db.Table("daily_report_export_references").Create(map[string]any{"generation": "a-export", "job_id": "pinned"}).Error)
	rows := []map[string]any{{"generation": "a-export", "source_id": 1}}
	for id := 1; id <= 4262; id++ {
		rows = append(rows, map[string]any{"generation": "b-abandoned", "source_id": id})
	}
	require.NoError(t, db.Table("billing_report_lines").CreateInBatches(rows, 250).Error)
	remaining := func(generation string) int64 {
		t.Helper()
		var n int64
		require.NoError(t, db.Table("billing_report_lines").Where("generation = ?", generation).Count(&n).Error)
		return n
	}

	// Supply two consecutive foreground observations. A rise in settlement
	// latency can reach the shared pause threshold.
	var window reportForegroundWindow
	var snapshot common.ReportForegroundSnapshot
	window.observe(now, snapshot, false)
	settlements := &snapshot.Operations[common.ReportForegroundSettlement]
	settlements.Completed = 10
	healthy := window.observe(now.Add(time.Second), snapshot, false)
	require.Equal(t, reportHealthy, healthy)
	settlements.Completed, settlements.Slow = 20, 8
	pressure := window.observe(now.Add(2*time.Second), snapshot, false)
	require.Equal(t, reportPause, pressure)

	baseline := common.CurrentReportForeground().Operations[common.ReportForegroundRequest].Completed
	level := healthy
	budget := dailyReportBudget{admission: func(context.Context) reportAdmissionDecision {
		return reportAdmissionDecision{at: now, pressure: level, localCompleted: baseline}
	}}
	ctx := model.WithLowPriorityDailyReport(context.WithValue(t.Context(), dailyReportCleanupWorkKey{}, true))
	ctx = budget.withWorkerContext(ctx)
	// Between commits the foreground can make and settle an actual wallet
	// reservation, including the API key delta, on the same database.
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{UserId: user.Id, TokenId: token.Id, TokenKey: token.Key, ForcePreConsume: true}
	info.UserSetting.BillingPreference = "wallet_only"
	checks := 0
	gate := func(ctx context.Context) error {
		if remaining("b-abandoned") == 2262 {
			checks++
			now = now.Add(time.Second)
			if checks == 1 {
				require.Nil(t, PreConsumeBilling(c, 100, info))
				quota, err := model.GetUserQuota(user.Id, true)
				require.NoError(t, err)
				require.Equal(t, initialQuota-100, quota)
				require.NoError(t, SettleBilling(c, info, 70))
				require.NoError(t, SettleBilling(c, info, 70))
				level = pressure
			} else {
				level = healthy
			}
		}
		return budget.gate(ctx)
	}
	ctx, stop := context.WithTimeout(ctx, 12*time.Second)
	defer stop()
	advanced, err := pruneBillingReportBacklog(ctx, now.Unix(), gate)
	require.NoError(t, err)
	require.True(t, advanced)
	require.Equal(t, 2, checks, "resume in the same window once shared admission allows it")
	assert.EqualValues(t, 3, budget.cleanupBatches)
	assert.EqualValues(t, 4262, budget.deletedLines)
	assert.Zero(t, remaining("b-abandoned"))
	assert.EqualValues(t, 1, remaining("a-export"))
	require.NoError(t, db.First(&user, user.Id).Error)
	require.NoError(t, db.First(&token, token.Id).Error)
	assert.Equal(t, initialQuota-70, user.Quota)
	assert.Equal(t, initialQuota-70, token.RemainQuota)
}

func TestBillingCleanupCancellationEndsPressureWait(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	_, err := pruneBillingReportBacklog(ctx, time.Now().Unix(), func(context.Context) error {
		calls++
		cancel()
		return model.ErrDailyReportResourcePressure
	})
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, 1, calls)
}
