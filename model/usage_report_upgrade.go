package model

import (
	"context"
	"sort"

	"gorm.io/gorm"
)

type usageLateTaskRefund struct {
	task *usageTaskRecord
	log  Log
}

// Compare against exactly the prior log boundary. The candidate still uses
// the current sources, including deliveries published after that boundary.
func verifyUsageMeterUpgrade(ctx context.Context, db *gorm.DB, prior usageReportDay, candidate *usageAggregation) error {
	baseline := candidate
	if candidate.sourceLogMaxID > prior.UpperLogID {
		quotas, err := usageTaskQuotasBeforeLateRefunds(ctx, db, candidate.lateTaskRefunds)
		if err != nil {
			return err
		}
		opts := candidate.opts
		opts.LogUpper, opts.upgradeFromLogID, opts.priorTaskQuota = &prior.UpperLogID, 0, quotas
		baseline, err = runUsageAggregation(withDailyReportLogOrder(ctx), candidate.period, opts)
		if err != nil {
			return err
		}
	}
	if baseline.scannedLogRows != prior.SourceRows {
		return errRetainedUsageEvidenceInsufficient
	}
	return verifyRetainedUsageCoverage(ctx, db, prior.Generation, baseline, prior.MeterVersion)
}

// A delivered refund records both balances in the same transaction as the
// funding change. Restore the before-balance only in the verification replay.
func usageTaskQuotasBeforeLateRefunds(ctx context.Context, db *gorm.DB, refunds []usageLateTaskRefund) (map[int64]int, error) {
	if len(refunds) == 0 {
		return nil, nil
	}
	ids := make([]int64, 0, len(refunds))
	quotas := make(map[int64]int)
	for _, refund := range refunds {
		if _, exists := quotas[refund.task.RowID]; !exists {
			ids = append(ids, refund.task.RowID)
			quotas[refund.task.RowID] = refund.task.Quota
		}
	}
	events := make(map[string]TaskBillingDelivery)
	size := dailyReportReadBatchSize(ctx, 200)
	for start := 0; start < len(ids); start += size {
		if err := usageReportBeforeBatch(ctx); err != nil {
			return nil, err
		}
		var batch []TaskBillingDelivery
		read, cancel := withDailyReportReadDeadline(ctx)
		err := db.WithContext(read).Where("task_row_id IN ? AND delivered_at > 0 AND suppress_log = ? AND event IN ?",
			ids[start:min(start+size, len(ids))], false, []string{"refund", "customer_refund", "adjustment"}).Find(&batch).Error
		cancel()
		if err != nil {
			return nil, err
		}
		for _, event := range batch {
			events[usageDeliveryRequestID(event.TaskRowID, event.Event)] = event
		}
	}
	sort.Slice(refunds, func(i, j int) bool {
		return events[refunds[i].log.RequestId].ID > events[refunds[j].log.RequestId].ID
	})
	for _, refund := range refunds {
		event, exists := events[refund.log.RequestId]
		if !exists || refund.log.TokenId != refund.task.PrivateData.TokenId || refund.log.ChannelId != refund.task.ChannelID ||
			refund.log.CreatedAt != event.CreatedAt || event.AfterQuota < 0 || event.BeforeQuota <= event.AfterQuota ||
			event.BeforeQuota-event.AfterQuota != refund.log.Quota || quotas[event.TaskRowID] != event.AfterQuota {
			return nil, errRetainedUsageEvidenceInsufficient
		}
		quotas[event.TaskRowID] = event.BeforeQuota
	}
	return quotas, nil
}
