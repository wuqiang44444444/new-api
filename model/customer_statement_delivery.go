package model

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const CustomerStatementFieldVersion = 36

func SupportsCustomerStatementDownload(version int) bool {
	return version == 35 || version == CustomerStatementFieldVersion
}

type CustomerStatementOptions struct {
	SummaryColumns []string `json:"summary_columns"`
	DetailColumns  []string `json:"detail_columns"`
	SummaryOnly    bool     `json:"summary_only,omitempty"`
	Coverage       string   `json:"coverage,omitempty"`
	CustomerName   string   `json:"customer_name,omitempty"`
}

type CustomerStatementScope struct {
	AppID      int               `json:"app_id,omitempty"`
	UnnamedKey bool              `json:"unnamed_key,omitempty"`
	Calendar   []ConsumptionDate `json:"calendar"`
}

func CustomerStatementName(ctx context.Context, userID int) (string, error) {
	var user User
	err := DB.WithContext(ctx).Unscoped().Select("id", "display_name", "username").First(&user, userID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	if user.DisplayName != "" {
		return user.DisplayName, err
	}
	return user.Username, err
}

// The lookup is scoped to the authenticated requester and matches the entire
// frozen selection and output options, including the report view.
func FindReusableCustomerStatement(ctx context.Context, actor, target int, filters CustomerExportFilters) (*CustomerExportJob, error) {
	encoded, err := common.Marshal(filters)
	if err != nil {
		return nil, err
	}
	return findReusableCustomerStatement(DB.WithContext(ctx), actor, target, string(encoded))
}

func CreateCustomerStatementJob(actor, target int, filters CustomerExportFilters, recheckStatement bool) (*CustomerExportJob, bool, error) {
	return createCustomerExportJob(actor, target, CustomerExportJobTypeConsumption, filters, recheckStatement)
}

func findReusableCustomerStatement(db *gorm.DB, actor, target int, filters string) (*CustomerExportJob, error) {
	var job CustomerExportJob
	err := db.
		Where("user_id = ? AND target_user_id = ? AND job_type = ? AND status = ? AND cancel_requested = ? AND expires_at > ? AND filters = ? AND error_code = ''",
			actor, target, CustomerExportJobTypeConsumption, CustomerExportJobStatusSucceeded, false, common.GetTimestamp(), filters).
		Order("id DESC").First(&job).Error
	if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && job.Filters != filters {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &job, nil
}

// An invalid part excludes the task from reuse without rewriting the historic
// manifest or preventing access to other intact files.
func MarkCustomerStatementFileUnavailable(ctx context.Context, job *CustomerExportJob) error {
	return DB.WithContext(ctx).Model(&CustomerExportJob{}).
		Where("job_id = ? AND user_id = ? AND status = ? AND error_code = ''", job.JobID, job.UserId, CustomerExportJobStatusSucceeded).
		Update("error_code", "file_unavailable").Error
}

func validateCustomerStatementPublication(tx *gorm.DB, selection ConsumptionSelection) error {
	days := selection.days()
	var locked []consumptionDay
	if err := lockForUpdate(tx).Select("day").Where("day IN ?", days).Order("day").Find(&locked).Error; err != nil {
		return err
	}
	if len(locked) != len(days) {
		return ErrConsumptionChanged
	}
	return NewConsumptionReader(tx, 0).Validate(tx.Statement.Context, selection.Actor, selection, true)
}
