package model

import (
	"context"
	"slices"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// CheckArtifact is for an already sealed object only. Scope and checksum
// must come from verified file contents, independently of the job applicant.
// Current revisions are required for reuse/continuation, not for downloading
// an unaltered historical artifact.
func (r ConsumptionReader) CheckArtifact(ctx context.Context, actor int, job CustomerExportJob, file CustomerExportArtifactFile, content ConsumptionFilter, now int64) error {
	if job.UserId != actor || job.TargetUserId != content.UserID || job.Status != CustomerExportJobStatusSucceeded || job.ExpiresAt <= now || job.CancelRequested || file.Sha256 == "" || file.ObjectKey == "" {
		return ErrConsumptionScope
	}
	if err := AuthorizeCustomerExportJob(ctx, &job); err != nil {
		return ErrConsumptionScope
	}
	filters, err := job.DecodeFilters()
	if err != nil || filters.StartTimestamp <= 0 || filters.StartTimestamp > content.Start || filters.EndTimestamp < content.End ||
		filters.TokenId != nil && *filters.TokenId != content.TokenID || filters.ChannelId != nil && *filters.ChannelId != content.ChannelID ||
		filters.ModelName != "" && filters.ModelName != content.Model || filters.TokenName != "" && filters.TokenName != content.TokenName {
		return ErrConsumptionScope
	}
	artifact := job.DecodeArtifact()
	if artifact == nil || artifact.ExpiresAt <= now || !slices.ContainsFunc(artifact.Files, func(f CustomerExportArtifactFile) bool {
		return f.ObjectKey == file.ObjectKey && f.Sha256 == file.Sha256 && f.SizeBytes == file.SizeBytes
	}) {
		return ErrConsumptionScope
	}
	if err := r.authorize(ctx, actor, content); err != nil {
		return err
	}
	if job.JobType != CustomerExportJobTypeConsumption || filters.Consumption == nil || filters.Consumption.Filter != content || len(filters.Consumption.Pins) == 0 {
		return ErrConsumptionScope
	}
	q := r.db.WithContext(ctx).Model(&consumptionException{}).Where("day IN ? AND level=? AND reason=?", filters.Consumption.days(), "range", "ownership")
	if content.UserID > 0 {
		q = q.Where("user_id IN ?", []int{0, content.UserID})
	}
	var risk consumptionException
	result := q.Select("day").Limit(1).Find(&risk)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected > 0 {
		return ErrConsumptionScope
	}
	return nil
}

// An ownership risk on a day blocks delivering that day's content to the
// customer, including a file or mail prepared before the risk was found.
func ConsumptionOwnershipRisk(ctx context.Context, db *gorm.DB, start, end int64, user int) (bool, error) {
	q := db.WithContext(ctx).Table("consumption_exceptions").Where("day>=? AND day<? AND reason=? AND level=?", start, end, "ownership", "range")
	if user > 0 {
		q = q.Where("user_id IN ?", []int{0, user})
	}
	var count int64
	err := q.Limit(1).Count(&count).Error
	return count > 0, err
}

func (r ConsumptionReader) AccountStatus(ctx context.Context, actor int, s ConsumptionSelection) (CustomerStatusReport, error) {
	f := s.Filter
	if f.View != "admin" || f.UserID != 0 || f.End-f.Start != billingReportDaySeconds || f.Model != "" {
		return CustomerStatusReport{}, ErrConsumptionScope
	}
	if err := r.Validate(ctx, actor, s, true); err != nil {
		return CustomerStatusReport{}, err
	}
	db := r.db.WithContext(ctx)
	out, err := customerAccountStatus(db, f.Start, f.End)
	if err != nil {
		return CustomerStatusReport{}, err
	}
	customers := s.factScope(db, "consumption_daily").Distinct("user_id").Where("customer_rows>0")
	var activity struct{ AccountsWithCalls, NewAccountsWithCalls int64 }
	err = db.Table("users").Where("role=? AND id IN (?)", common.RoleCommonUser, customers).
		Select("COUNT(*) AS accounts_with_calls, COUNT(CASE WHEN created_at>=? AND created_at<? THEN 1 END) AS new_accounts_with_calls", f.Start, f.End).Scan(&activity).Error
	if err != nil {
		return CustomerStatusReport{}, err
	}
	out.WalletLowThreshold = common.QuotaRemindThreshold
	out.AccountsWithCalls, out.NewAccountsWithCalls = activity.AccountsWithCalls, activity.NewAccountsWithCalls
	return out, r.Validate(ctx, actor, s, true)
}
