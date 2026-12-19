package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConsumptionHandoffDatabase(t *testing.T) {
	ctx, db, w, day := consumptionTestWorker(t, "parallel")
	now := common.GetTimestamp()
	require.NoError(t, db.Migrator().CreateTable(&SystemTask{}, &SystemInstance{}, &BillingStatementAudit{}, &CustomerExportJob{}, &CustomerExportSlot{}, &ResourceAlertEpisode{}, &ResourceAlertDelivery{}))
	old := SystemTask{TaskID: w.taskID, Type: UsageReportTaskType, Status: SystemTaskStatusRunning, LockedBy: w.runnerID, ActiveKey: common.GetPointer("old"), State: "historic checkpoint"}
	require.NoError(t, db.Create(&old).Error)
	require.NoError(t, db.Create(&SystemInstance{NodeName: "other", Info: "{}", LastSeenAt: now}).Error)
	jobs := []CustomerExportJob{
		{JobID: "partial", JobType: CustomerExportJobTypeUsageSummary, SlotId: 1, Status: CustomerExportJobStatusRunning, LeaseUntil: now + 60, Executor: "old", Artifact: "private part", ExpiresAt: now + 300},
		{JobID: "paused", JobType: CustomerExportJobTypeStatementArchive, Status: CustomerExportJobStatusQueued},
		{JobID: "done", JobType: CustomerExportJobTypeStatementSummary, Status: CustomerExportJobStatusSucceeded, Artifact: "delivered", ExpiresAt: now + 300},
		{JobID: "logs", JobType: CustomerExportJobTypeUsageLogs, SlotId: 2, Status: CustomerExportJobStatusQueued},
	}
	require.NoError(t, db.Create(&jobs).Error)
	require.NoError(t, db.Create(&[]CustomerExportSlot{{ID: 1, JobID: "partial"}, {ID: 2, JobID: "logs"}}).Error)
	require.NoError(t, db.Create(&[]ResourceAlertEpisode{{ID: 1, Resource: PersonalUsageReportMail}, {ID: 2, Resource: WalletSummaryMail}}).Error)
	require.NoError(t, db.Create(&[]ResourceAlertDelivery{{ID: 1, EpisodeID: 1, Status: MailDeliverySending, LeaseUntil: now + 5}, {ID: 2, EpisodeID: 2, Status: MailDeliveryPending}, {ID: 3, EpisodeID: 1, Recipient: "retry", Status: MailDeliveryRetryWait}}).Error)
	require.ErrorIs(t, consumptionHandoff(ctx, db, now), ErrBillingStatementMaintenanceActive)
	require.NoError(t, db.Model(&SystemInstance{}).Where("node_name=?", "other").Update("info", `{"consumption":2}`).Error)
	require.ErrorIs(t, consumptionHandoff(ctx, db, now), ErrBillingStatementMaintenanceActive)
	require.ErrorIs(t, consumptionHandoff(ctx, db, now+6), ErrBillingStatementMaintenanceActive)
	require.NoError(t, db.Model(&SystemTaskLock{}).Where("type=?", BillingComparisonTaskType).Update("locked_until", now).Error)
	require.ErrorIs(t, consumptionHandoff(ctx, db, now), ErrBillingStatementMaintenanceActive)
	var unchanged []CustomerExportJob
	require.NoError(t, db.Order("id").Find(&unchanged).Error)
	assert.Equal(t, jobs, unchanged)
	require.NoError(t, consumptionHandoff(ctx, db, now+6))
	var current []CustomerExportJob
	require.NoError(t, db.Order("id").Find(&current).Error)
	require.Len(t, current, 4)
	assert.Equal(t, CustomerExportJobStatusCancelled, current[0].Status)
	assert.Zero(t, current[0].LeaseUntil)
	assert.Zero(t, current[0].SlotId)
	assert.Equal(t, jobs[0].Artifact, current[0].Artifact)
	assert.Equal(t, jobs[0].ExpiresAt, current[0].ExpiresAt)
	assert.Equal(t, CustomerExportJobStatusCancelled, current[1].Status)
	assert.Equal(t, jobs[2:], current[2:])
	var mail []string
	require.NoError(t, db.Model(&ResourceAlertDelivery{}).Order("id").Pluck("status", &mail).Error)
	assert.Equal(t, []string{MailDeliveryUnknown, MailDeliveryPending, MailDeliveryStopped}, mail)
	require.ErrorIs(t, w.build(ctx, day, day+100000, consumptionInputPage()), ErrSystemTaskLockLost)
	var retired SystemTask
	require.NoError(t, db.First(&retired).Error)
	assert.Equal(t, old.State, retired.State)
	assert.Nil(t, retired.ActiveKey)
	require.NoError(t, db.Model(&SystemTaskLock{}).Where("type=?", UsageReportTaskType).Updates(map[string]any{"task_id": "current", "locked_by": "owner", "locked_until": now + 300}).Error)
	require.NoError(t, consumptionHandoff(ctx, db, now+10))
	w.taskID = "current"
	require.NoError(t, w.build(ctx, day, day+100000, consumptionInputPage()))
	// A rollback ran after the handoff and queued an old export again.
	back := now + 20
	require.NoError(t, db.Model(&SystemInstance{}).Where("node_name=?", "other").Updates(map[string]any{"info": "{}", "last_seen_at": back}).Error)
	queued := CustomerExportJob{JobID: "rollback", JobType: CustomerExportJobTypeStatementArchive, SlotId: 3, Status: CustomerExportJobStatusQueued}
	require.NoError(t, db.Create(&queued).Error)
	require.NoError(t, db.Create(&CustomerExportSlot{ID: 3, JobID: "rollback"}).Error)
	reentry := back + SystemInstanceStaleAfterSeconds + 1
	require.NoError(t, consumptionHandoff(ctx, db, reentry))
	require.NoError(t, db.Take(&queued, "job_id=?", "rollback").Error)
	assert.Equal(t, CustomerExportJobStatusCancelled, queued.Status)
	assert.Zero(t, queued.SlotId)
	// A plain V2 restart afterwards keeps the current V2 lease.
	require.NoError(t, db.Model(&SystemTaskLock{}).Where("type=?", UsageReportTaskType).Updates(map[string]any{"task_id": "current", "locked_by": "owner", "locked_until": reentry + 300}).Error)
	hidden := CustomerExportJob{JobID: "hidden", JobType: CustomerExportJobTypeStatementArchive, SlotId: 3, Status: CustomerExportJobStatusQueued}
	require.NoError(t, db.Create(&hidden).Error)
	require.NoError(t, db.Model(&CustomerExportSlot{}).Where("id=3").Update("job_id", "hidden").Error)
	require.NoError(t, db.Model(&SystemInstance{}).Where("node_name=?", "other").Updates(map[string]any{"info": `{"consumption":2}`, "last_seen_at": reentry + 9}).Error)
	require.NoError(t, consumptionHandoff(ctx, db, reentry+10))
	require.NoError(t, db.First(&hidden).Error)
	assert.Equal(t, CustomerExportJobStatusCancelled, hidden.Status)
	assert.Zero(t, hidden.SlotId)
	var lease SystemTaskLock
	require.NoError(t, db.Where("type=?", UsageReportTaskType).Take(&lease).Error)
	assert.Equal(t, "current", lease.TaskID)
	// A rollback changing the maintenance generation survives heartbeat replacement.
	var maintenance BillingStatementMaintenance
	require.NoError(t, db.First(&maintenance).Error)
	require.NoError(t, db.Model(&maintenance).Update("generation", maintenance.Generation+1).Error)
	require.NoError(t, consumptionHandoff(ctx, db, reentry+20))
	require.NoError(t, db.Where("type=?", UsageReportTaskType).Take(&lease).Error)
	assert.Empty(t, lease.TaskID)
	require.NoError(t, db.Model(&BillingStatementMaintenance{}).Where("id=1").Updates(map[string]any{"enabled": true, "reason": "operator"}).Error)
	require.ErrorIs(t, consumptionHandoff(ctx, db, now+11), ErrBillingStatementMaintenanceActive)
}

func TestConsumptionLegacyHeartbeatExpiry(t *testing.T) {
	_, db, _, now := consumptionTestWorker(t, "sqlite")
	require.NoError(t, db.Migrator().CreateTable(&SystemInstance{}, &BillingStatementAudit{}))
	require.NoError(t, db.Create(&[]SystemInstance{{NodeName: "oldest", Info: "{}", LastSeenAt: now - 14}, {NodeName: "other", Info: "{}", LastSeenAt: now}, {NodeName: "new", Info: `{"consumption":2}`, LastSeenAt: now + 80}}).Error)
	err := checkConsumptionOwners(db, now+90)
	require.ErrorIs(t, err, ErrBillingStatementMaintenanceActive)
	assert.ErrorContains(t, err, "heartbeat")
	assert.ErrorContains(t, err, "1s")
	require.NoError(t, db.Model(&SystemTaskLock{}).Where("type=?", BillingComparisonTaskType).Update("locked_until", 0).Error)
	require.NoError(t, checkConsumptionOwners(db, now+91))
}
