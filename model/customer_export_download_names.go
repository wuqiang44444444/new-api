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
func (job *CustomerExportJob) DownloadNames(artifact *CustomerExportArtifact, customerName string) []string {
	return job.exportFileNames(artifact, customerName, time.Time{})
}

// DownloadNamesAt names a delivery at signing time, independently of when its
// reusable files were generated or the task was requested.
func (job *CustomerExportJob) DownloadNamesAt(artifact *CustomerExportArtifact, customerName string, requestedAt time.Time) []string {
	return job.exportFileNames(artifact, customerName, requestedAt)
}

func (job *CustomerExportJob) exportFileNames(artifact *CustomerExportArtifact, customerName string, requestedAt time.Time) []string {
	files := make([]string, len(artifact.Files))
	for i, file := range artifact.Files {
		files[i] = file.FileName
	}
	if requestedAt.IsZero() && job.JobType != CustomerExportJobTypeUsageLogs {
		return files
	}
	filters, err := job.DecodeFilters()
	if err != nil {
		return files
	}
	kind := "usage-logs"
	if job.JobType == CustomerExportJobTypeConsumption {
		switch {
		case filters.Consumption != nil && filters.Consumption.Filter.View == "upstream":
			kind = "upstream-usage"
			customerName = ""
		case filters.Statement != nil:
			kind = "customer-statement"
			customerName = filters.Statement.CustomerName
		case job.TargetUserId > 0:
			kind = "customer-consumption"
		default:
			kind = "all-customers-consumption"
			customerName = ""
		}
	}
	if label := safeCustomerFilenameLabel(customerName); label != "" {
		kind += "-" + label
	} else if !requestedAt.IsZero() && job.TargetUserId > 0 && kind != "upstream-usage" {
		kind += fmt.Sprintf("-customer-%d", job.TargetUserId)
	}
	zone := UsageAnalyticsZone()
	base := kind
	if filters.StartTimestamp > 0 && filters.EndTimestamp > filters.StartTimestamp {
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
		base += "-" + period
	} else if requestedAt.IsZero() {
		return files
	}
	if requestedAt.IsZero() && job.CreatedAt > 0 {
		requestedAt = time.Unix(job.CreatedAt, 0)
	}
	for i, file := range artifact.Files {
		name := base
		extension := path.Ext(file.FileName)
		if filters.Statement != nil && job.JobType == CustomerExportJobTypeConsumption {
			if i == 0 {
				name += "-summary"
			} else {
				name += fmt.Sprintf("-details-part-%03d", i)
				extension = ".csv.gz"
			}
		}
		if !requestedAt.IsZero() {
			name += "-" + requestedAt.In(zone).Format("20060102-150405")
		}
		if len(files) > 1 && filters.Statement == nil {
			name += fmt.Sprintf("-part%02d", i+1)
		}
		files[i] = name + extension
	}
	return files
}
