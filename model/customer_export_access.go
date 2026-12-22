package model

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"gorm.io/gorm"
)

// Apply the current log policy at submission, execution and download.
func AuthorizeLogExport(ctx context.Context, actorID, targetID int, filters CustomerExportFilters) error {
	if actorID <= 0 {
		return ErrCustomerExportNotFound
	}
	var actor User
	if err := DB.WithContext(ctx).Select("id", "role", "status").First(&actor, actorID).Error; err != nil {
		return err
	}
	return actor.authorizeLogExport(targetID, filters)
}

func (actor User) authorizeLogExport(targetID int, filters CustomerExportFilters) error {
	settings := operation_setting.GetLogSetting()
	if targetID <= 0 || actor.Status != common.UserStatusEnabled ||
		actor.Role < common.RoleAdminUser && (actor.Id != targetID || filters.ChannelId != nil || filters.UpstreamRequestId != "" || !settings.UserExportEnabled) ||
		filters.StartTimestamp <= 0 || filters.EndTimestamp <= filters.StartTimestamp ||
		filters.EndTimestamp-filters.StartTimestamp > min(settings.MaxRangeSeconds(), 31*billingReportDaySeconds) {
		return ErrCustomerExportNotFound
	}
	return nil
}

// Resolve the explicit administrator username filter once, then freeze the
// durable customer ID on the job; later renames cannot redirect the export.
func ResolveCustomerExportUserId(ctx context.Context, username string) (int, error) {
	var user User
	err := DB.WithContext(ctx).Unscoped().Select("id").Where("username = ?", username).First(&user).Error
	return user.Id, err
}

func AuthorizeCustomerExportJob(ctx context.Context, job *CustomerExportJob) error {
	if job.UserId <= 0 {
		return ErrCustomerExportNotFound
	}
	var actor User
	if err := DB.WithContext(ctx).Select("id", "role", "status").First(&actor, job.UserId).Error; err != nil {
		return err
	}
	return actor.authorizeExportJob(job)
}

func (actor User) authorizeExportJob(job *CustomerExportJob) error {
	if actor.Id != job.UserId {
		return ErrCustomerExportNotFound
	}
	if job.JobType == CustomerExportJobTypeConsumption {
		filters, err := job.DecodeFilters()
		s := filters.Consumption
		if err != nil || s == nil || s.Actor != job.UserId || s.Filter.UserID != job.TargetUserId || s.Filter.Start != filters.StartTimestamp || s.Filter.End != filters.EndTimestamp {
			return ErrCustomerExportNotFound
		}
		if err := actor.authorizeConsumption(job.UserId, s.Filter); err != nil {
			return ErrCustomerExportNotFound
		}
		return nil
	}
	if job.JobType != CustomerExportJobTypeUsageLogs {
		return ErrCustomerExportNotFound
	}
	filters, err := job.DecodeFilters()
	if err != nil {
		return ErrCustomerExportNotFound
	}
	return actor.authorizeLogExport(job.TargetUserId, filters)
}

// Historical logs can outlive a deleted account. The admin still has to
// select an existing identity or a customer with original settlement events.
func CheckCustomerExportTarget(ctx context.Context, userID int, start, end int64) error {
	var user User
	err := DB.WithContext(ctx).Unscoped().Select("id").Take(&user, userID).Error
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if start <= 0 || end <= start || end-start > min(operation_setting.GetLogSetting().MaxRangeSeconds(), 31*billingReportDaySeconds) {
		return ErrCustomerExportNotFound
	}
	params := CustomerExportBatchParams{UserId: userID, StartTimestamp: start, EndTimestamp: end, Limit: 1, settlementOnly: true}
	db, closeDB, err := params.logDB(ctx, false)
	if err != nil {
		return err
	}
	defer closeDB()
	var history struct{ UserId int }
	return db.Model(&Log{}).Scopes(customerSettlementLogs).Select("user_id").Where("user_id=? AND created_at>=? AND created_at<?", userID, start, end).Take(&history).Error
}
