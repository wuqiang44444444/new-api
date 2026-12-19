package model

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Retained solely to drain old leases at handoff.
const BillingComparisonTaskType = "billing_day_comparison"

// Check for a legacy worker seen since the last handoff, including a rollback.
func lastOldReportHeartbeat(db *gorm.DB, since int64) (int64, error) {
	var infos []SystemInstance
	if err := db.Model(&SystemInstance{}).Select("last_seen_at,info").Where("last_seen_at>=?", since).Order("last_seen_at DESC").Find(&infos).Error; err != nil {
		return 0, err
	}
	for _, raw := range infos {
		var protocol struct {
			Consumption int `json:"consumption"`
		}
		if common.UnmarshalJsonStr(raw.Info, &protocol) != nil || protocol.Consumption != 2 {
			return raw.LastSeenAt, nil
		}
	}
	return 0, nil
}

func lastConsumptionHandoff(db *gorm.DB, generation int64) (int64, error) {
	key := fmt.Sprintf("consumption-handoff:%d", generation)
	var at int64
	err := db.Model(&BillingStatementAudit{}).Select("COALESCE(MAX(created_at),0)").
		Where("actor_id=0 AND action=? AND (idempotency_key=? OR idempotency_key LIKE ?)", "consumption_handoff", key, key+":%").Scan(&at).Error
	return at, err
}

func checkConsumptionOwners(db *gorm.DB, now int64) error {
	live, err := lastOldReportHeartbeat(db, now-SystemInstanceStaleAfterSeconds)
	if err != nil {
		return err
	}
	if live > 0 {
		return fmt.Errorf("%w: legacy report instance heartbeat still active, expires in %ds unless renewed", ErrBillingStatementMaintenanceActive, live+SystemInstanceStaleAfterSeconds+1-now)
	}
	var maintenance BillingStatementMaintenance
	if err := db.First(&maintenance, billingStatementMaintenanceRowID).Error; err != nil {
		return err
	}
	if maintenance.Enabled {
		generation, err := comparisonMaintenance(db)
		if err != nil {
			return err
		}
		if generation == 0 || generation != maintenance.Generation {
			return fmt.Errorf("%w: report maintenance enabled", ErrBillingStatementMaintenanceActive)
		}
	}
	if !maintenance.Enabled {
		at, err := lastConsumptionHandoff(db, maintenance.Generation)
		if err != nil {
			return err
		}
		if at > 0 {
			rolledBack, err := lastOldReportHeartbeat(db, at)
			if err != nil || rolledBack == 0 {
				return err
			}
		}
	}
	var active int64
	if err := db.Model(&SystemTaskLock{}).Where("type IN ? AND locked_until>?", []string{BillingComparisonTaskType, MonthArchiveTaskType}, now).Count(&active).Error; err != nil {
		return err
	}
	if active != 0 {
		return fmt.Errorf("%w: active verification or archive lease", ErrBillingStatementMaintenanceActive)
	}
	return nil
}

func PrepareConsumption(ctx context.Context, main, logs *gorm.DB, now time.Time) error {
	if main == nil || logs == nil || !DailyReportSourceSupported() {
		return errMissingReportSource
	}
	if err := checkConsumptionOwners(main.WithContext(ctx), now.Unix()); err != nil {
		return err
	}
	if err := prepareConsumptionStorage(ctx, main, logs, now); err != nil {
		return err
	}
	return consumptionHandoff(ctx, main, common.GetTimestamp())
}

func consumptionHandoff(ctx context.Context, db *gorm.DB, now int64) error {
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		kinds := []string{UsageReportTaskType, BillingComparisonTaskType, SystemTaskTypeUsageReportMail, MonthArchiveTaskType}
		// Match the leased writer's lock order. Invalidate old task IDs only
		// once per maintenance lineage, never on a second V2 node's startup.
		var leases []SystemTaskLock
		if err := lockForUpdate(tx).Where("type IN ?", kinds).Order("type").Find(&leases).Error; err != nil {
			return err
		}
		var m BillingStatementMaintenance
		if err := lockForUpdate(tx).First(&m, billingStatementMaintenanceRowID).Error; err != nil {
			return err
		}
		if err := checkConsumptionOwners(tx, now); err != nil {
			return err
		}
		// Legacy-only exports cannot belong to a V2 runner. Node heartbeats
		// can be overwritten, so retire these even on a same-generation restart.
		if err := retireConsumptionExports(tx, now); err != nil {
			return err
		}
		generation := m.Generation
		if m.Enabled {
			generation++
		}
		key := fmt.Sprintf("consumption-handoff:%d", generation)
		at, err := lastConsumptionHandoff(tx, generation)
		if err != nil {
			return err
		}
		if at > 0 {
			if m.Enabled {
				return ErrBillingStatementVersionConflict
			}
			// A plain V2 restart keeps valid V2 leases. Re-entry after a
			// rollback drains the old version's work again.
			rolledBack, err := lastOldReportHeartbeat(tx, at)
			if err != nil || rolledBack == 0 {
				return err
			}
			key = fmt.Sprintf("%s:%d", key, now)
		}
		if err := tx.Model(&SystemTaskLock{}).Where("type IN ?", kinds).Updates(map[string]any{"locked_by": "", "task_id": "", "locked_until": 0, "updated_at": now}).Error; err != nil {
			return err
		}
		if err := tx.Model(&SystemTask{}).Where("type IN ? AND status IN ?", kinds, activeSystemTaskStatuses()).Updates(map[string]any{"status": SystemTaskStatusFailed, "active_key": nil, "locked_by": "", "error": "report_version_retired", "updated_at": now}).Error; err != nil {
			return err
		}
		if err := retireConsumptionDeliveries(tx, now); err != nil {
			return err
		}
		if m.Enabled {
			if err := tx.Model(&m).Updates(map[string]any{"enabled": false, "reason": "", "generation": generation, "updated_at": now}).Error; err != nil {
				return err
			}
		}
		return tx.Create(&BillingStatementAudit{Action: "consumption_handoff", IdempotencyKey: key, Reason: "consumption-v2", CreatedAt: now}).Error
	})
}

func retireConsumptionExports(tx *gorm.DB, now int64) error {
	types := append(slices.Clone(retiredStatementExports), CustomerExportJobTypeUsageSummary, retiredStatementVersionJobType)
	var jobs []CustomerExportJob
	if err := lockForUpdate(tx).Select("id,job_id,slot_id").Where("job_type IN ? AND status IN ?", types, []CustomerExportJobStatus{CustomerExportJobStatusQueued, CustomerExportJobStatusRunning, CustomerExportJobStatusCancelWait}).Order("id").Find(&jobs).Error; err != nil {
		return err
	}
	for _, job := range jobs {
		if job.SlotId != 0 {
			if err := freeCustomerExportSlot(tx, job.JobID); err != nil {
				return err
			}
		}
		if err := tx.Model(&job).Updates(map[string]any{"status": CustomerExportJobStatusCancelled, "active_key": nil, "slot_id": 0, "executor": "", "lease_until": 0, "cancel_requested": true, "finished_at": now, "updated_at": now, "error_code": "report_version_retired"}).Error; err != nil {
			return err
		}
	}
	return nil
}
func retireConsumptionDeliveries(tx *gorm.DB, now int64) error {
	episodes := tx.Model(&ResourceAlertEpisode{}).Select("id").Where("resource IN ?", []string{PersonalUsageReportMail, PlatformUsageReportMail, CustomerStatusReportMail})
	var sending []ResourceAlertDelivery
	if err := lockForUpdate(tx).Select("id,lease_until").Where("episode_id IN (?) AND status IN ?", episodes, []string{MailDeliveryPending, MailDeliveryRetryWait, MailDeliverySending}).Order("id").Find(&sending).Error; err != nil {
		return err
	}
	for _, d := range sending {
		if d.LeaseUntil > now {
			return ErrBillingStatementMaintenanceActive
		}
	}
	if err := tx.Model(&ResourceAlertDelivery{}).Where("episode_id IN (?) AND status IN ?", episodes, []string{MailDeliveryPending, MailDeliveryRetryWait}).Updates(map[string]any{"status": MailDeliveryStopped, "stop_reason": "report_version_retired", "lease_until": 0, "lease_owner": ""}).Error; err != nil {
		return err
	}
	return tx.Model(&ResourceAlertDelivery{}).Where("episode_id IN (?) AND status=? AND lease_until<=?", episodes, MailDeliverySending, now).Updates(map[string]any{"status": MailDeliveryUnknown, "stop_reason": "report_version_retired", "lease_until": 0, "lease_owner": ""}).Error
}
