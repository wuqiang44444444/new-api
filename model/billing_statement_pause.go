package model

import (
	"sync/atomic"

	"gorm.io/gorm"
)

// The gateway starts closed until the durable handoff is verified.
var statementPause atomic.Bool

func BillingStatementsPaused() bool { return statementPause.Load() }

// PauseBillingStatements is called before the Gateway initializes databases,
// runs jobs or serves requests. Never gate funding or task delivery on it.
func PauseBillingStatements() {
	statementPause.Store(true)
}

const statementPauseReason = "gateway:statement-pause-v1"

// Source retention is still authoritative when writers no longer maintain
// revisions. Preserve the former behavior of unrelated, untracked databases.
func billingRetentionReadable() bool {
	return DB != nil && BillingStatementVersionTopologyOK() && DB.Migrator().HasTable(&BillingStatementRetention{})
}

func StatementTaskPaused(kind string) bool {
	return kind == SystemTaskTypeLogCleanup || BillingStatementsPaused() && (kind == UsageReportTaskType || kind == SystemTaskTypeUsageReportMail)
}

const CustomerExportJobTypeUpstreamDetails = "upstream_details"
const CustomerExportJobTypeUpstreamSummary = "upstream_summary"

// Only the handoff and legacy inventory need these identifiers.
var retiredStatementExports = []string{CustomerExportJobTypeStatementDetails, CustomerExportJobTypeStatementArchive, CustomerExportJobTypeStatementSummary, CustomerExportJobTypeCustomerStatements, CustomerExportJobTypeUpstreamDetails, CustomerExportJobTypeUpstreamSummary}

func runnableCustomerExports(db *gorm.DB) *gorm.DB {
	return db.Where("job_type IN ?", []string{CustomerExportJobTypeConsumption, CustomerExportJobTypeUsageLogs})
}
