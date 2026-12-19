package model

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

func leasedReportTransaction(ctx context.Context, db *gorm.DB, kind, taskID, runnerID string, write func(*gorm.DB) error) error {
	writeCtx, cancel := context.WithTimeout(ctx, dailyReportBatchTimeout(ctx))
	defer cancel()
	return db.WithContext(writeCtx).Transaction(func(tx *gorm.DB) error {
		var lease SystemTaskLock
		if err := lockForUpdate(tx).Where("type = ? AND task_id = ? AND locked_by = ? AND locked_until >= ?",
			kind, taskID, runnerID, common.GetTimestamp()).Take(&lease).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrSystemTaskLockLost
			}
			return err
		}
		return write(tx)
	})
}
