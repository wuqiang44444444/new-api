package model

import (
	"context"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
)

type CustomerStatementDetailExportDay struct {
	Date           string `json:"date"`
	StartTimestamp int64  `json:"start_timestamp"`
	EndTimestamp   int64  `json:"end_timestamp"` // exclusive
	Incomplete     bool   `json:"incomplete,omitempty"`
}

func (report *BillingReportManifest) CustomerStatementDetailExportDays(ctx context.Context, userID int) ([]CustomerStatementDetailExportDay, error) {
	days := make([]CustomerStatementDetailExportDay, 0, len(report.generations))
	if len(report.generations) == 0 {
		return days, nil
	}
	db, closeSource, err := report.archiveDB(ctx, DB, userID)
	if err != nil {
		return nil, err
	}
	defer closeSource()
	var generations []string
	if db.Dialector.Name() == "sqlite" && DB.Dialector.Name() == "postgres" {
		if err := db.Model(&billingReportLine{}).Where("generation IN ? AND user_id=? AND fund_group<>''", report.ids(), userID).Distinct("generation").Pluck("generation", &generations).Error; err != nil {
			return nil, err
		}
	} else {
		// Probe each pinned day once in a single round trip. A correlated
		// EXISTS can become a hash semi-join scanning every month.
		selects := make([]string, 0, len(report.generations))
		args := make([]any, 0, len(report.generations))
		for _, day := range report.generations {
			line := billingLinesForDay(db, day.Start).Model(&billingReportLine{}).
				Select("generation").Where("generation = ? AND user_id = ? AND fund_group <> ?", day.ID, userID, "").
				Order("source_id")
			// Keep the one-row bound visible to PostgreSQL's generic plan.
			selects = append(selects, "SELECT generation FROM (? LIMIT 1) AS billing_day")
			args = append(args, line)
		}
		if err := db.Raw(strings.Join(selects, " UNION ALL "), args...).Scan(&generations).Error; err != nil {
			return nil, err
		}
	}
	populated := make(map[string]bool, len(generations))
	for _, id := range generations {
		populated[id] = true
	}
	now := common.GetTimestamp()
	for i := len(report.generations) - 1; i >= 0; i-- {
		row := report.generations[i]
		if !populated[row.ID] || row.Start > now {
			continue
		}
		end := row.Start + billingReportDaySeconds
		days = append(days, CustomerStatementDetailExportDay{
			Date: time.Unix(row.Start, 0).In(UsageAnalyticsZone()).Format(time.DateOnly), StartTimestamp: row.Start, EndTimestamp: end,
			Incomplete: row.Incomplete || row.AsOf < end+dailyReportCloseDelay,
		})
	}
	return days, nil
}

// A frozen month can contain millions of lines. Check each date using the
// version/time index and return only the date boundaries with a matching line.
func CustomerStatementVersionDetailExportDays(ctx context.Context, version *BillingStatementVersion, start, end int64) ([]CustomerStatementDetailExportDay, error) {
	db := DB.WithContext(ctx)
	var selects []string
	var args []any
	now := common.GetTimestamp()
	for day := start; day < end && day <= now; day += billingReportDaySeconds {
		lines := db.Model(&BillingStatementVersionLine{}).Select("created_at").
			Where("version_id = ? AND created_at >= ? AND created_at < ?", version.ID, day, day+billingReportDaySeconds).
			Order("created_at ASC").Limit(1)
		selects = append(selects, "SELECT created_at FROM (?) AS billing_day")
		args = append(args, lines)
	}
	var starts []int64
	if len(selects) > 0 {
		if err := db.Raw(strings.Join(selects, " UNION ALL ")+" ORDER BY created_at DESC", args...).Scan(&starts).Error; err != nil {
			return nil, err
		}
	}
	days := make([]CustomerStatementDetailExportDay, 0, len(starts))
	for _, at := range starts {
		day := start + (at-start)/billingReportDaySeconds*billingReportDaySeconds
		days = append(days, CustomerStatementDetailExportDay{
			Date: time.Unix(day, 0).In(UsageAnalyticsZone()).Format(time.DateOnly), StartTimestamp: day, EndTimestamp: day + billingReportDaySeconds,
		})
	}
	return days, nil
}
