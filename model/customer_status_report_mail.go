package model

import (
	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const CustomerStatusReportMail = "customer_status_report"

type CustomerStatusReport struct {
	NewAccounts              int64
	EnabledAccounts          int64
	DisabledAccounts         int64
	NonPositiveWallets       int64
	PositiveLowWallets       int64
	WalletLowThreshold       int
	AccountsWithCalls        int64
	NewAccountsWithCalls     int64
	AccountsWithFailures     int64
	AccountsWithOnlyFailures int64
}

func customerAccountStatus(db *gorm.DB, start, end int64) (CustomerStatusReport, error) {
	result := CustomerStatusReport{WalletLowThreshold: common.QuotaRemindThreshold}

	// Count signups that were subsequently soft-deleted, while excluding deleted
	// rows from the current account status and wallet counts.
	err := db.Unscoped().Model(&User{}).Where("role = ?", common.RoleCommonUser).Select(`
		COUNT(CASE WHEN created_at >= ? AND created_at < ? THEN 1 END) AS new_accounts,
		COUNT(CASE WHEN deleted_at IS NULL AND status = ? THEN 1 END) AS enabled_accounts,
		COUNT(CASE WHEN deleted_at IS NULL AND status = ? THEN 1 END) AS disabled_accounts,
		COUNT(CASE WHEN deleted_at IS NULL AND status = ? AND quota <= 0 THEN 1 END) AS non_positive_wallets,
		COUNT(CASE WHEN deleted_at IS NULL AND status = ? AND quota > 0 AND quota < ? THEN 1 END) AS positive_low_wallets`,
		start, end, common.UserStatusEnabled, common.UserStatusDisabled, common.UserStatusEnabled, common.UserStatusEnabled, result.WalletLowThreshold).Scan(&result).Error
	return result, err
}
