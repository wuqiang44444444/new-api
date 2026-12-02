package service

import (
	"context"
	"fmt"

	"github.com/QuantumNous/new-api/model"
)

func freezeBillingExportReport(ctx context.Context, filters *model.CustomerExportFilters, version string) (context.Context, error) {
	if len(version) > billingExportVersionMaxBytes {
		return ctx, fmt.Errorf("%w: invalid billing report version", ErrCustomerExportInvalidRequest)
	}
	bound, report, err := model.ResolveBillingReport(ctx, filters.StartTimestamp, filters.EndTimestamp-1, version)
	if err != nil {
		return ctx, err
	}
	if !report.HasCurrentDetailProjection() {
		return ctx, fmt.Errorf("%w: billing report version is unavailable", ErrCustomerExportInvalidRequest)
	}
	filters.BillingReportVersion = report.Version
	filters.BillingReportCoverage = &model.BillingExportCoverage{
		PublishedDays: report.PublishedDays, ExpectedDays: report.ExpectedDays,
		IncompleteDays: report.IncompleteDays, EstimatedAt: report.EstimatedAt,
	}
	return bound, nil
}

const billingExportVersionMaxBytes = 1024
const dailyBillingExportFieldVersion = 28
const customerStatementDayExportFieldVersion = 29
const singleCustomerDayExportFieldVersion = 30
const statementInputTokenSplitFieldVersion = 32
const customerStatementDetailFieldVersion = billingUnitPriceExportFieldVersion
const priorDailyBillingExportFieldVersion = 26

// Only formats known to contain the same frozen input can adopt the new
// projection. A staged file must continue using the format that created it.
func upgradeUnstagedBillingExport(ctx context.Context, job *model.CustomerExportJob, filters *model.CustomerExportFilters) error {
	legacyDaily := isDailyBillingExport(job.JobType) && filters.BillingDate == "" &&
		filters.FieldVersion == priorDailyBillingExportFieldVersion && filters.BillingReportVersion != ""
	legacyUsage := job.JobType == model.CustomerExportJobTypeUsageSummary && len(filters.UsageReportDays) > 0 &&
		filters.FieldVersion > 0 && filters.FieldVersion < priorUsageAnalyticsExportFieldVersion
	if (!legacyDaily && !legacyUsage) || job.Artifact != "" {
		return nil
	}
	filters.FieldVersion = customerExportFormatVersion(job.JobType)
	if legacyDaily {
		filters.FieldVersion = dailyBillingExportFieldVersion
	} else {
		filters.FieldVersion = priorUsageAnalyticsExportFieldVersion
	}
	filters.Language = billingExportLanguage
	return model.UpgradeCustomerExportFormat(ctx, job, *filters)
}

func customerExportFormatVersion(jobType string) int {
	switch jobType {
	case model.CustomerExportJobTypeUsageSummary:
		return usageAnalyticsExportFieldVersion
	case model.CustomerExportJobTypeUpstreamSummary, model.CustomerExportJobTypeUpstreamDetails:
		return upstreamCancellationExportFieldVersion
	case model.CustomerExportJobTypeStatementSummary, model.CustomerExportJobTypeStatementDetails,
		model.CustomerExportJobTypeStatementVersion, model.CustomerExportJobTypeCustomerStatements,
		model.CustomerExportJobTypeUsageLogs:
		return billingUnitPriceExportFieldVersion
	default:
		return customerExportFieldVersion
	}
}

func supportsLegacyBillingExportFormat(jobType string, filters model.CustomerExportFilters) bool {
	switch jobType {
	case model.CustomerExportJobTypeUsageSummary:
		return filters.FieldVersion == priorUsageAnalyticsExportFieldVersion
	case model.CustomerExportJobTypeStatementDetails:
		return filters.FieldVersion == dailyBillingExportFieldVersion ||
			filters.FieldVersion == singleCustomerDayExportFieldVersion && customerStatementUsesDailyParts(filters) ||
			filters.FieldVersion == statementInputTokenSplitFieldVersion
	case model.CustomerExportJobTypeStatementVersion:
		return filters.FieldVersion == customerStatementExportFieldVersion || filters.FieldVersion == statementInputTokenSplitFieldVersion
	case model.CustomerExportJobTypeCustomerStatements:
		return filters.FieldVersion == dailyBillingExportFieldVersion && filters.BillingDate == "" ||
			filters.FieldVersion == customerStatementDayExportFieldVersion && filters.BillingDate != ""
	case model.CustomerExportJobTypeUpstreamSummary, model.CustomerExportJobTypeUpstreamDetails:
		return filters.FieldVersion == dailyBillingExportFieldVersion || filters.FieldVersion == billingUnitPriceExportFieldVersion
	case model.CustomerExportJobTypeStatementSummary:
		return filters.FieldVersion == dailyBillingExportFieldVersion
	case model.CustomerExportJobTypeUsageLogs:
		return filters.FieldVersion == customerExportFieldVersion
	default:
		return false
	}
}

func isDailyBillingExport(jobType string) bool {
	switch jobType {
	case model.CustomerExportJobTypeStatementSummary, model.CustomerExportJobTypeStatementDetails,
		model.CustomerExportJobTypeUpstreamSummary, model.CustomerExportJobTypeUpstreamDetails, model.CustomerExportJobTypeCustomerStatements:
		return true
	default:
		return false
	}
}
