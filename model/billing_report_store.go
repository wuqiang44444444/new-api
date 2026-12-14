package model

import (
	"context"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const billingReportDaySeconds int64 = 86400

const BillingReportGenerationIDLength = 32

type billingReportHead struct {
	Start      int64  `gorm:"primaryKey;autoIncrement:false"`
	Generation string `gorm:"size:32;not null"`
	AsOf       int64
	CheckedAt  int64 `json:"-"`
}

// CustomerBillingDetailProjectionVersion versions frozen detail separately from monetary replay and CSV.
const CustomerBillingDetailProjectionVersion = 3

type billingReportGeneration struct {
	MonthStart              int64 `json:"-" gorm:"->:false;<-:create"`
	OriginalReplayVersion   int
	DetailProjectionVersion int
	ID                      string `gorm:"size:32;primaryKey"`
	Start                   int64
	AsOf                    int64
	UpperLogID              int64
	Rows                    int64
	Incomplete              bool
	Published               bool
	RetiredAt               int64 `gorm:"index"`
	CreatedAt               int64

	IssueRows                  int64
	HistoricalSource           string `gorm:"size:24"`
	HistoricalCoverageComplete bool
}

type billingReportCustomerDay struct {
	Generation string `gorm:"size:32;primaryKey"`
	UserID     int    `gorm:"primaryKey;autoIncrement:false;index"`
	Summary    BillingStatementJSON
	Leaves     BillingStatementJSON
}

type billingReportUpstreamDay struct {
	Generation string `gorm:"size:32;primaryKey"`
	ChannelID  int    `gorm:"primaryKey;autoIncrement:false"`
	Payload    BillingStatementJSON
}

type billingReportLine struct {
	MonthStart        int64  `json:"-" gorm:"->:false;<-:create"`
	Generation        string `gorm:"size:32;primaryKey;index:idx_brl_customer,priority:1;index:idx_brl_channel,priority:1;index:idx_brl_fund,priority:1"`
	SourceID          int64  `gorm:"primaryKey;autoIncrement:false;index:idx_brl_customer,priority:3;index:idx_brl_channel,priority:3;index:idx_brl_fund,priority:4"`
	UserID            int    `gorm:"index:idx_brl_customer,priority:2;index:idx_brl_fund,priority:2"`
	ChannelID         int    `gorm:"index:idx_brl_channel,priority:2"`
	TokenID           int
	LogType           int
	CreatedAt         int64
	RequestID         string `gorm:"size:64"`
	CustomerRequestID string `gorm:"size:64"`
	UpstreamRequestID string `gorm:"size:128"`
	CustomerModel     string `gorm:"size:255"`
	ProviderModel     string `gorm:"size:255"`
	ModelFallback     bool
	BillingMode       string `gorm:"size:32"`
	TokenName         string
	GroupName         string
	FundGroup         string `gorm:"size:75;index:idx_brl_fund,priority:3"`
	Customer          BillingStatementJSON
	Upstream          BillingStatementJSON
	OriginalExact     string
	URLKey            string
	Username          string
	RootTaskRef       string
	CustomerCharge    int64
	BillableRequests  int64
	InputTokens       int64
	OutputTokens      int64
	EvidenceTags      string

	ReplayIssue             string `gorm:"size:64"`
	PriceIssue              string `gorm:"size:40"`
	PreviousOriginalMissing bool
	PreviousOriginal        string `gorm:"size:32"`
}

type BillingReportManifest struct {
	Paused           bool   `json:"paused,omitempty"`
	LastPublishedDay string `json:"last_published_day,omitempty"`
	UsageReportRebuildStatus
	Version         string   `json:"version"`
	PublishedDays   int      `json:"published_days"`
	IncompleteDays  int      `json:"incomplete_days,omitempty"`
	IncompleteDates []string `json:"incomplete_dates,omitempty"`
	ExpectedDays    int      `json:"expected_days"`
	MissingDays     []string `json:"missing_days,omitempty"`
	AsOf            int64    `json:"as_of"`
	EstimatedAt     int64    `json:"estimated_at,omitempty"`
	Estimated       bool     `json:"estimated,omitempty"`
	generations     []billingReportGeneration
}

var ErrBillingReportChanged = common.NewMessage("This billing report has changed. Refresh the report and try again.")

type billingReportContextKey struct{}

func BillingReportFromContext(ctx context.Context) *BillingReportManifest {
	report, _ := ctx.Value(billingReportContextKey{}).(*BillingReportManifest)
	return report
}

// ResolveBillingReport pins the date map once. A requested generation must have
// match the current date map for the entire period. Empty coverage has its own token.
func ResolveBillingReport(ctx context.Context, start, end int64, version string) (context.Context, *BillingReportManifest, error) {
	return resolveBillingReport(ctx, DB.WithContext(ctx), start, end, version, "")
}

// ResolveAcceptedBillingExport reads only generations pinned by this active job.
func ResolveAcceptedBillingExport(ctx context.Context, start, end int64, version, jobID string) (context.Context, *BillingReportManifest, error) {
	if jobID == "" || version == "" {
		return ctx, nil, common.NewMessage("Invalid billing report version")
	}
	return resolveBillingReport(ctx, DB.WithContext(ctx), start, end, version, jobID)
}

func resolveBillingReport(ctx context.Context, db *gorm.DB, start, end int64, version, jobID string) (context.Context, *BillingReportManifest, error) {
	if start <= 0 || end < start || end-start > 31*billingReportDaySeconds {
		return ctx, nil, common.NewMessage("Invalid time range")
	}

	if version != "" && version != "-" {
		ids := strings.Split(version, ",")
		if len(ids) > 31 {
			return ctx, nil, common.NewMessage("Invalid billing report version")
		}
		for _, id := range ids {
			if len(id) != BillingReportGenerationIDLength {
				return ctx, nil, common.NewMessage("Invalid billing report version")
			}
		}
	}
	now := common.GetTimestamp()
	today := time.Unix(now, 0).In(UsageAnalyticsZone())
	todayStart := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, today.Location()).Unix()
	report := &BillingReportManifest{Version: "-", Paused: BillingStatementsPaused() && jobID == ""}
	for day := start; day <= min(end, todayStart); day += billingReportDaySeconds {
		report.ExpectedDays++
	}
	var rows []billingReportGeneration
	switch {
	case jobID != "" && version == "-":
	case jobID != "":
		ids := strings.Split(version, ",")
		query := db.Where("id IN ? AND published = ? AND start >= ? AND start <= ?", ids, true, start, end).
			Where("EXISTS (?)", activeDailyReportExports(db).Select("1").Where("ref.job_id = ? AND ref.generation = billing_report_generations.id", jobID))
		if err := query.Order("start ASC").Find(&rows).Error; err != nil {
			return ctx, nil, err
		}
		if len(rows) != len(ids) {
			return ctx, nil, common.NewMessage("Billing report version is unavailable")
		}
	default:
		if err := db.Table("billing_report_generations AS generation").Select("generation.*").
			Joins("JOIN billing_report_heads AS head ON head.generation = generation.id").
			Where("head.start >= ? AND head.start <= ?", start, min(end, todayStart)).
			Order("head.start ASC").Find(&rows).Error; err != nil {
			return ctx, nil, err
		}
	}
	var issues map[int64]bool
	if len(rows) > 0 {
		var err error
		issues, err = dailyReportCoverageIssues(db.Session(&gorm.Session{NewDB: true}), DailyReportBilling, start, end+1)
		if err != nil {
			return ctx, nil, err
		}
	}
	ids := make([]string, 0, len(rows))
	seen := make(map[int64]bool, len(rows))
	selected := rows[:0]
	for _, row := range rows {
		date := time.Unix(row.Start, 0).In(UsageAnalyticsZone()).Format(time.DateOnly)
		if jobID == "" && (row.OriginalReplayVersion != CustomerOriginalReplayVersion ||
			row.DetailProjectionVersion != CustomerBillingDetailProjectionVersion) {
			report.RebuildingDays = append(report.RebuildingDays, date)
			seen[row.Start] = true
			continue
		}
		if row.HistoricalSource == dailyReportSourceMissing {
			if jobID != "" {
				return ctx, nil, common.NewMessage("Billing report version is unavailable")
			}
			report.SourceUnavailableDays = append(report.SourceUnavailableDays, date)
			seen[row.Start] = true
			continue
		}
		if jobID == "" && row.Start < todayStart && row.AsOf < row.Start+billingReportDaySeconds+dailyReportCloseDelay {
			continue
		}
		row.Incomplete = row.Incomplete || issues[row.Start]
		selected = append(selected, row)
		if report.Paused {
			report.LastPublishedDay = date
		}
		if seen[row.Start] {
			return ctx, nil, common.NewMessage("Invalid billing report version")
		}
		seen[row.Start] = true
		ids = append(ids, row.ID)
		if report.AsOf == 0 || row.AsOf < report.AsOf {
			report.AsOf = row.AsOf
		}
		if row.Incomplete {
			report.IncompleteDays++
		}
		if row.AsOf < row.Start+billingReportDaySeconds+dailyReportCloseDelay {
			report.Estimated = true
			report.EstimatedAt = max(report.EstimatedAt, row.AsOf)
		}
	}
	for day := range report.ExpectedDays {
		at := start + int64(day)*billingReportDaySeconds
		if !seen[at] {
			report.MissingDays = append(report.MissingDays, time.Unix(at, 0).In(UsageAnalyticsZone()).Format(time.DateOnly))
		}
	}
	if len(ids) > 0 {
		report.Version = strings.Join(ids, ",")
	}
	if jobID == "" && version != "" && version != report.Version {
		return ctx, nil, ErrBillingReportChanged
	}
	report.PublishedDays = len(ids)
	report.generations = selected
	return context.WithValue(ctx, billingReportContextKey{}, report), report, nil
}

func (report *BillingReportManifest) ids() []string {
	ids := make([]string, 0, len(report.generations))
	for _, row := range report.generations {
		ids = append(ids, row.ID)
	}
	return ids
}

// HasCurrentDetailProjection checks the frozen source of a new export.
func (report *BillingReportManifest) HasCurrentDetailProjection() bool {
	for _, day := range report.generations {
		if day.DetailProjectionVersion != CustomerBillingDetailProjectionVersion {
			return false
		}
	}
	return true
}

func (report *BillingReportManifest) lines(ctx context.Context) *gorm.DB {
	source, _ := ctx.Value(billingDetailReaderKey{}).(*gorm.DB)
	if source == nil {
		source = DB
	}
	db := source.WithContext(ctx).Model(&billingReportLine{}).Where("generation IN ?", report.ids())
	if db.Dialector.Name() == "postgres" {
		starts := make([]int64, 0, len(report.generations))
		for _, day := range report.generations {
			starts = append(starts, day.Start)
		}
		db = db.Where("(month_start IN ? OR month_start IS NULL)", billingLineMonths(starts))
	}
	return db
}
