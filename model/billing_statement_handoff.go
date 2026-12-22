package model

import (
	"fmt"

	"gorm.io/gorm"
)

// comparisonMaintenance returns the generation of an audited system pause, or
// zero when the pause was not taken by the gateway itself.
func comparisonMaintenance(db *gorm.DB) (int64, error) {
	var m BillingStatementMaintenance
	if err := db.Session(&gorm.Session{}).First(&m, billingStatementMaintenanceRowID).Error; err != nil {
		return 0, err
	}
	if !m.Enabled || m.Reason != statementPauseReason {
		return 0, nil
	}
	var audit BillingStatementAudit
	if err := db.Select("id", "created_at").Where("idempotency_key = ? AND action = ? AND actor_id = ? AND reason = ?", fmt.Sprintf("statement-pause:%d", m.Generation), "maintenance_begin", 0, statementPauseReason).Take(&audit).Error; err != nil {
		return 0, err
	}
	if audit.CreatedAt <= 0 {
		return 0, ErrBillingStatementMaintenanceActive
	}
	return m.Generation, nil
}
