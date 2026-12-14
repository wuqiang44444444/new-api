package model

import (
	"context"
	"fmt"
	"time"
)

// Only the administrator's customer list exposes the global review dates.
func (report *BillingReportManifest) IncludeIncompleteDates() {
	report.IncompleteDates = nil
	for _, g := range report.generations {
		if g.Incomplete {
			report.IncompleteDates = append(report.IncompleteDates, time.Unix(g.Start, 0).In(UsageAnalyticsZone()).Format(time.DateOnly))
		}
	}
}

type IncompleteBillingDay struct {
	SummaryOnly  bool                       `json:"summary_only,omitempty"`
	CustomerRows int64                      `json:"customer_rows"`
	NetQuota     int64                      `json:"net_quota"`
	Total        int                        `json:"total"`
	Page         int                        `json:"page"`
	PageSize     int                        `json:"page_size"`
	Items        []unmatchedBillingDelivery `json:"items"`
}

type unmatchedBillingDelivery struct {
	TaskRowID   int64  `json:"task_row_id,string"`
	UserID      int    `json:"user_id"`
	Event       string `json:"event"`
	CreatedAt   int64  `json:"created_at"`
	BeforeQuota int    `json:"before_quota"`
	AfterQuota  int    `json:"after_quota"`
}

// Compare with the published lines, not the live logs. A cleanup may have
// removed a log that is still accounted for in this exact generation.
// Delivery checkpoints are never added to the customer's net amount.
func GetIncompleteBillingDay(ctx context.Context, start int64, page int) (*IncompleteBillingDay, error) {
	report := BillingReportFromContext(ctx)
	if report == nil || page < 1 {
		return nil, ErrBillingReportChanged
	}
	var g billingReportGeneration
	for _, row := range report.generations {
		if row.Start == start && row.Published && row.Incomplete {
			g = row
			break
		}
	}
	if g.ID == "" {
		return nil, ErrBillingReportChanged
	}
	day := &BillingReportManifest{generations: []billingReportGeneration{g}}
	result := &IncompleteBillingDay{Page: page, PageSize: 50, Items: []unmatchedBillingDelivery{}}
	if g.HistoricalSource == dailyReportSourceSummary {
		result.SummaryOnly = true
	} else if err := result.readPublishedEntries(ctx, day, g); err != nil {
		return nil, err
	}
	_, current, err := ResolveBillingReport(ctx, start, start+billingReportDaySeconds-1, g.ID)
	if err != nil {
		return nil, err
	}
	if current.IncompleteDays != 1 {
		return nil, ErrBillingReportChanged
	}
	return result, nil
}

func (result *IncompleteBillingDay) readPublishedEntries(ctx context.Context, day *BillingReportManifest, g billingReportGeneration) error {
	ctx, closeDB, err := day.detailContext(ctx, 0)
	if err != nil {
		return err
	}
	defer closeDB()
	start := g.Start
	var count int64
	err = day.lines(ctx).Select("COUNT(*), COUNT(CASE WHEN user_id > 0 AND fund_group <> '' THEN 1 END), COALESCE(SUM(CASE WHEN user_id > 0 AND fund_group <> '' THEN customer_charge ELSE 0 END),0)").
		Row().Scan(&count, &result.CustomerRows, &result.NetQuota)
	if err != nil {
		return err
	}
	if count != g.Rows {
		return ErrBillingReportChanged
	}
	// Only hold the daily task keys and the fields required by the worker's
	// matching rule. Multiple occurrences of the same key never match.
	type publishedEvent struct {
		user, channel, token, kind, quota int
		created                           int64
	}
	keys := make(map[string]publishedEvent)
	lines, err := day.lines(ctx).Select("request_id,user_id,channel_id,token_id,log_type,ABS(customer_charge),created_at").
		Where("request_id LIKE ? AND fund_group <> ''", "task-billing:%").Rows()
	if err != nil {
		return err
	}
	for lines.Next() {
		var key string
		var line publishedEvent
		if err := lines.Scan(&key, &line.user, &line.channel, &line.token, &line.kind, &line.quota, &line.created); err != nil {
			lines.Close()
			return err
		}
		if _, exists := keys[key]; exists {
			line.user = 0
		}
		keys[key] = line
	}
	if err := lines.Err(); err != nil {
		return err
	}
	rows, err := DB.WithContext(ctx).Table("task_billing_deliveries AS d").
		Select("d.task_row_id, COALESCE(t.user_id, 0), d.event, d.created_at, d.before_quota, d.after_quota, COALESCE(t.channel_id,0), COALESCE(t.app_id,0), t.private_data").
		Joins("LEFT JOIN tasks AS t ON t.id = d.task_row_id").
		Where("d.created_at >= ? AND d.created_at < ? AND d.delivered_at > 0 AND COALESCE(d.suppress_log, ?) = ?", start, start+billingReportDaySeconds, false, false).
		Order("d.created_at, d.id").Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var e unmatchedBillingDelivery
		var task Task
		if err := rows.Scan(&e.TaskRowID, &e.UserID, &e.Event, &e.CreatedAt, &e.BeforeQuota, &e.AfterQuota, &task.ChannelId, &task.AppID, &task.PrivateData); err != nil {
			return err
		}
		if line, ok := keys[fmt.Sprintf("task-billing:%d:%s", e.TaskRowID, e.Event)]; ok && e.UserID > 0 && line.user > 0 {
			task.UserId = e.UserID
			event := TaskBillingDelivery{Event: e.Event, CreatedAt: e.CreatedAt, BeforeQuota: e.BeforeQuota, AfterQuota: e.AfterQuota}
			log := Log{UserId: line.user, ChannelId: line.channel, TokenId: line.token, Type: line.kind, Quota: line.quota, CreatedAt: line.created}
			if matchesBillingDelivery(&task, event, log) {
				continue
			}
		}
		if result.Total/result.PageSize == result.Page-1 {
			result.Items = append(result.Items, e)
		}
		result.Total++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return nil
}
