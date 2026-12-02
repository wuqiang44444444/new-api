package model

import (
	"context"
	"fmt"
	"path"
	"strings"
	"time"
	"unicode"
)

// CustomerDownloadLabel is called after authorizing access to the customer export.
func CustomerDownloadLabel(ctx context.Context, userID int) string {
	if userID <= 0 {
		return ""
	}
	var customer User
	if err := DB.WithContext(ctx).Unscoped().Select("display_name", "username").First(&customer, userID).Error; err != nil {
		return ""
	}
	if label := safeCustomerFilenameLabel(customer.DisplayName); label != "" {
		return label
	}
	return safeCustomerFilenameLabel(customer.Username)
}

func safeCustomerFilenameLabel(name string) string {
	var label strings.Builder
	for _, r := range strings.TrimSpace(name) {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || strings.ContainsRune(`<>:"/\|?*`, r) {
			r = '-'
		}
		if label.Len() >= 80 {
			break
		}
		label.WriteRune(r)
	}
	return strings.Trim(label.String(), " .-")
}

// DownloadNames derives presentation names from the frozen export scope. Stored
// filenames and object keys still identify files for retries, checks and cleanup.
func (job *CustomerExportJob) DownloadNames(artifact *CustomerExportArtifact, customerName string) (archive string, files []string) {
	files = make([]string, len(artifact.Files))
	for i, file := range artifact.Files {
		files[i] = file.FileName
	}
	archive = "customer-export.zip"
	filters, err := job.DecodeFilters()
	if err != nil || filters.StartTimestamp <= 0 || filters.EndTimestamp <= filters.StartTimestamp {
		if job.JobType == CustomerExportJobTypeStatementArchive && len(files) == 1 {
			archive = files[0]
		}
		return archive, files
	}
	var kind string
	statementDetails := job.JobType == CustomerExportJobTypeStatementDetails || job.JobType == CustomerExportJobTypeStatementArchive
	switch job.JobType {
	case CustomerExportJobTypeStatementDetails, CustomerExportJobTypeStatementArchive:
		kind = "statement-details"
		if filters.Language == "zh" {
			kind = "账单明细"
		}
	case CustomerExportJobTypeStatementSummary,
		CustomerExportJobTypeCustomerStatements, CustomerExportJobTypeUsageLogs,
		CustomerExportJobTypeUsageSummary, CustomerExportJobTypeUpstreamDetails, CustomerExportJobTypeUpstreamSummary:
		kind = strings.ReplaceAll(job.JobType, "_", "-")
	default:
		return archive, files
	}
	if customerName != "" {
		if statementDetails {
			kind = customerName + "-" + kind
		} else {
			kind += "-" + customerName
		}
	}
	zone := UsageAnalyticsZone()
	start := time.Unix(filters.StartTimestamp, 0).In(zone)
	end := time.Unix(filters.EndTimestamp, 0).In(zone)
	first, last := start.Format(time.DateOnly), end.Add(-time.Second).Format(time.DateOnly)
	period := first
	monthStart := time.Date(start.Year(), start.Month(), 1, 0, 0, 0, 0, zone)
	if start.Equal(monthStart) && end.Equal(monthStart.AddDate(0, 1, 0)) {
		period = start.Format("2006-01")
	} else if first != last {
		period += "_to_" + last
	}
	base := kind + "-" + period
	coverage := filters.BillingReportCoverage
	if len(artifact.MissingDates) > 0 || len(filters.UsageIncompleteDates) > 0 ||
		(coverage != nil && (coverage.PublishedDays < coverage.ExpectedDays || coverage.IncompleteDays > 0)) {
		base += "-partial"
	}
	if !statementDetails && job.CreatedAt > 0 {
		base += "-" + time.Unix(job.CreatedAt, 0).In(zone).Format("20060102-150405")
	}
	for i, file := range artifact.Files {
		name := base
		if len(files) > 1 {
			name += fmt.Sprintf("-part%02d", i+1)
		}
		files[i] = name + path.Ext(file.FileName)
	}
	return base + ".zip", files
}
