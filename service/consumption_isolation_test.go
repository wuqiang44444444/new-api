package service

import (
	"context"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Count even ignored SQL failures without retaining statements or payloads.
type consumptionAccessProbe struct {
	logger.Interface
	touches atomic.Int64
}

func (p *consumptionAccessProbe) Trace(_ context.Context, _ time.Time, sql func() (string, int64), _ error) {
	statement, _ := sql()
	if strings.Contains(strings.ToLower(statement), "consumption_") {
		p.touches.Add(1)
	}
}

func TestConsumptionReportStorageOffline(t *testing.T) {
	truncate(t)
	db, logs, export := model.DB, model.LOG_DB, common.DataExportEnabled
	require.Same(t, db, logs)
	require.False(t, db.Migrator().HasTable("consumption_details"))
	probe := &consumptionAccessProbe{Interface: logger.Discard}
	model.DB = db.Session(&gorm.Session{Logger: probe})
	model.LOG_DB = model.DB
	common.DataExportEnabled = false
	t.Cleanup(func() { model.DB, model.LOG_DB, common.DataExportEnabled = db, logs, export })
	// A failed read must be visible to the probe even if its caller ignores the error.
	require.Error(t, model.DB.Exec("SELECT 1 FROM consumption_details").Error)
	require.EqualValues(t, 1, probe.touches.Swap(0))
	const user = 9921
	seedUser(t, user, 900)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	committed, err := model.RecordSynchronousConsume(c, user, 0, 0, true, model.RecordConsumeLogParams{Quota: 10, Other: model.NewLogOther()}, nil)
	require.NoError(t, err)
	require.True(t, committed)

	task := makeTask(user, 0, 100, 0, BillingSourceWallet, 0)
	task.PrivateData.AsyncBilling = &model.TaskAsyncBillingContext{State: model.TaskBillingStatePending}
	require.NoError(t, task.InsertWithContext(t.Context()))
	DeliverTaskBillingLogs(t.Context(), task.ID, 10)
	task.PrivateData.AsyncBilling.Operation = "settle"
	applied, delta, err := model.ApplyTaskBillingTarget(task, 80)
	require.NoError(t, err)
	require.True(t, applied)
	require.Equal(t, -20, delta)
	DeliverTaskBillingLogs(t.Context(), task.ID, 10)
	pending, err := model.PendingTaskBillingDeliveries(t.Context(), task.ID, 10)
	require.NoError(t, err)
	assert.Empty(t, pending)
	assert.Equal(t, 910, getUserQuota(t, user))
	var count int64
	require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("user_id=?", user).Count(&count).Error)
	assert.EqualValues(t, 3, count)
	assert.Zero(t, probe.touches.Load())
}
