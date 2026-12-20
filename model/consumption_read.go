package model

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

var (
	ErrConsumptionScope   = errors.New("invalid consumption scope")
	ErrConsumptionChanged = errors.New("consumption report changed")
)

// Start and End are Shanghai midnights, End exclusive. View is set by
// the authenticated entry, never by an HTTP filter.
type ConsumptionFilter struct {
	View string

	Start       int64  `form:"start"`
	End         int64  `form:"end"`
	UserID      int    `form:"user_id"`
	AppID       int    `form:"app_id"`
	TokenID     int    `form:"token_id"`
	UnnamedKey  bool   `form:"unnamed_key" json:",omitempty"`
	TokenName   string `form:"token_name"`
	Model       string `form:"model"`
	ChannelID   int    `form:"channel_id"`
	AddressID   int64  `form:"address_id"`
	Provider    string `form:"provider"`
	Protocol    string `form:"protocol"`
	Group       string `form:"group"`
	Order       string `form:"order" json:",omitempty"`
	Metric      string `form:"metric" json:",omitempty"`
	Asc         bool   `form:"asc" json:",omitempty"`
	CompareFrom int64  `form:"compare_from" json:",omitempty"`
	Host        string `form:"host" json:",omitempty"`
	Dispatch    string `form:"dispatch" json:",omitempty"`
	PendingOnly bool   `form:"pending_only" json:",omitempty"`
}

type ConsumptionDate struct {
	ConsumptionRebuildStatus
	Day            int64  `json:"day"`
	Status         string `json:"status"`
	Unassigned     int64  `json:"unassigned,omitempty"`
	SourceGap      string `json:"source_gap,omitempty"`
	SourceComplete bool   `json:"source_complete,omitempty"`
	Gap            bool   `json:"gap,omitempty"`
	Failed         bool   `json:"failed,omitempty"`
	Restricted     bool   `json:"restricted,omitempty"`

	Ranges int64 `json:"ranges,omitempty"`
}

type consumptionPin struct {
	Day, PublishedAt, Revision     int64
	Ranges, Unassigned, Partial    int64
	Gap, Restricted, OwnershipRisk bool
	Complete                       bool `json:",omitempty"`
}

// Internal job data only. A requester cannot submit a date list, revision
// or continuation state. The API serializes ConsumptionPage instead.
type ConsumptionSelection struct {
	Actor     int
	Filter    ConsumptionFilter
	Calendar  []ConsumptionDate
	Pins      []consumptionPin
	Hosts     map[int]string `json:",omitempty"`
	Deleted   []int          `json:",omitempty"`
	Addresses []int64        `json:",omitempty"`
	// Current display labels are not part of the frozen selection or its version.
	channelNames map[int]string
}

type ConsumptionReader struct {
	db                   *gorm.DB
	first                int64
	scheduled            bool
	omitPriceExpression  bool
	currentCustomerNames bool
}

func (r ConsumptionReader) WithoutPriceExpression() ConsumptionReader {
	r.omitPriceExpression = true
	return r
}

// WithCurrentCustomerNames enables account labels for the admin `rank` view.
func (r ConsumptionReader) WithCurrentCustomerNames() ConsumptionReader {
	r.currentCustomerNames = true
	return r
}

func ScheduledConsumptionReader() ConsumptionReader {
	r := NewConsumptionReader(DB, 0)
	r.scheduled = true
	return r
}

// Background exports have their own pool. Never borrow a foreground
// connection when the scheduler could not open its data source.
func ConsumptionExportReader(ctx context.Context) (ConsumptionReader, error) {
	source, ok := ctx.Value(usageReportSourceKey{}).(usageReportSource)
	if !ok || source.main == nil {
		return ConsumptionReader{}, ErrDailyReportResourcePressure
	}
	return ConsumptionReader{db: source.main, scheduled: true}, nil
}

func NewConsumptionReader(db *gorm.DB, first int64) ConsumptionReader {
	return ConsumptionReader{db: db, first: first}
}

func (r ConsumptionReader) authorize(ctx context.Context, actor int, f ConsumptionFilter) error {
	if r.db == nil || actor <= 0 {
		return ErrConsumptionScope
	}
	var user User
	result := r.db.WithContext(ctx).Select("id,role,status").Where("id=?", actor).Limit(1).Find(&user)
	if result.Error != nil {
		return result.Error
	}
	return user.authorizeConsumption(actor, f)
}

func (user User) authorizeConsumption(actor int, f ConsumptionFilter) error {
	if actor <= 0 || f.UserID < 0 || f.AppID < 0 || f.TokenID < 0 || f.AddressID < 0 || f.ChannelID < 0 ||
		f.Start <= 0 || f.End <= f.Start || consumptionDate(f.Start) != f.Start || consumptionDate(f.End) != f.End || f.End-f.Start > 366*billingReportDaySeconds {
		return ErrConsumptionScope
	}
	if !f.validPresentation() {
		return ErrConsumptionScope
	}
	switch f.View {
	case "self":
		if f.UserID != actor {
			return ErrConsumptionScope
		}
	case "admin", "upstream":
	default:
		return ErrConsumptionScope
	}
	if f.View != "upstream" && (f.ChannelID != 0 || f.AddressID != 0 || f.Provider != "" || f.Protocol != "" || f.Group == "channel" || f.Group == "provider") {
		return ErrConsumptionScope
	}
	if f.UnnamedKey && (f.TokenID == 0 || f.TokenName != "") {
		return ErrConsumptionScope
	}
	if f.UserID == 0 && (f.AppID != 0 || f.TokenID != 0 || f.TokenName != "") {
		return ErrConsumptionScope
	}
	switch f.Group {
	case "dispatch":
		if f.Dispatch != "" {
			return ErrConsumptionScope
		}
	case "host_model":
		if f.Host == "" {
			return ErrConsumptionScope
		}
	case "total", "day", "model", "key", "customer", "rank", "channel", "provider", "detail":
	default:
		return ErrConsumptionScope
	}
	if f.View == "self" && (f.Group == "rank" || f.Group == "customer") {
		return ErrConsumptionScope
	}
	if user.Id != actor || user.Status != common.UserStatusEnabled || f.View != "self" && user.Role < common.RoleAdminUser {
		return ErrConsumptionScope
	}
	return nil
}

// One small result per published day. The admin-wide revision is a sum
// of monotone counters, not a scan of the underlying consumption rows.
func (r ConsumptionReader) pins(ctx context.Context, f ConsumptionFilter, days []int64, gaps map[int64]consumptionSourceGap) ([]consumptionPin, error) {
	db := r.db.WithContext(ctx)
	version := "revision"
	if f.View == "upstream" {
		version = "revision + upstream_revision"
	}
	q := db.Table("consumption_revisions").Select("day,SUM("+version+") AS revision").Group("day").Where("day>=? AND day<?", f.Start, f.End)
	if f.UserID > 0 {
		q = q.Where("user_id=?", f.UserID)
	} else if f.View != "upstream" {
		q = q.Where("user_id>0")
	}
	risks := db.Table("consumption_exceptions").Select("day,COUNT(*) AS ranges,MIN(CASE WHEN reason='ownership' THEN user_id END) AS affected").Group("day").Where("day>=? AND day<? AND level=?", f.Start, f.End, "range")
	if f.UserID > 0 {
		risks = risks.Where("user_id IN ?", []int{0, f.UserID})
	}
	waiting := db.Table("consumption_opens").Select("day,COUNT(*) AS unassigned").Where("user_id>0 AND day>=? AND day<?", f.Start, f.End).Group("day")
	if f.AppID > 0 {
		waiting = waiting.Where("app_id=?", f.AppID)
	}
	if f.UserID > 0 {
		waiting = waiting.Where("user_id=?", f.UserID)
	}
	heads := db.Table("consumption_days d").Where("d.day>=? AND d.day<? AND d.published_at>0", f.Start, f.End)
	if days != nil {
		heads = heads.Where("d.day IN ?", days)
	}
	var pins []consumptionPin
	err := heads.Select(`d.day,d.published_at,COALESCE(unsafe.ranges,0) AS ranges,COALESCE(w.unassigned,0) AS unassigned,COALESCE(r.revision,0) AS revision,
 unsafe.day IS NOT NULL AS gap, unsafe.affected IS NOT NULL AS ownership_risk, (unsafe.affected IS NOT NULL AND (? > 0 OR unsafe.affected=0)) AS restricted`, f.UserID).
		Joins("LEFT JOIN (?) w ON w.day=d.day", waiting).
		Joins("LEFT JOIN (?) r ON r.day=d.day", q).
		Joins("LEFT JOIN (?) unsafe ON unsafe.day=d.day", risks).Order("d.day").Scan(&pins).Error
	for i := range pins {
		p := &pins[i]
		gap := gaps[naturalMonthStartAt(p.Day)]
		p.Partial = gap.Count
		p.Gap = p.Gap || p.Partial > 0
		p.Complete = gap.Complete > 0 && !p.Gap
	}
	return pins, err
}

type consumptionSourceGap struct{ PeriodStart, Count, Complete int64 }

func (r ConsumptionReader) sourceGaps(ctx context.Context, f ConsumptionFilter) (map[int64]consumptionSourceGap, error) {
	months := []int64{0}
	for m := time.Unix(naturalMonthStartAt(f.Start), 0).In(UsageAnalyticsZone()); m.Unix() < f.End; m = m.AddDate(0, 1, 0) {
		months = append(months, m.Unix())
	}
	byMonth := make(map[int64]consumptionSourceGap, len(months))
	q := r.db.WithContext(ctx).Model(&BillingStatementRetention{}).Where("period_start IN ?", months).
		Where("((status=? AND (detail IS NULL OR detail <> ?)) OR (status=? AND user_id=0 AND period_start>0))",
			BillingStatementRetentionPartial, billingStatementSourceLogWriteFailed, BillingStatementRetentionComplete)
	if f.UserID > 0 {
		q = q.Where("user_id IN ?", []int{0, f.UserID})
	}
	var partial []consumptionSourceGap
	if err := q.Select("period_start,SUM(CASE WHEN status=? THEN 1 ELSE 0 END) AS count,SUM(CASE WHEN status=? THEN 1 ELSE 0 END) AS complete",
		BillingStatementRetentionPartial, BillingStatementRetentionComplete).Group("period_start").Scan(&partial).Error; err != nil {
		return nil, err
	}
	for _, gap := range partial {
		byMonth[gap.PeriodStart] = gap
	}
	global := byMonth[0]
	for _, month := range months[1:] {
		g := byMonth[month]
		g.Count += global.Count

		byMonth[month] = g
	}
	return byMonth, nil
}

func (r ConsumptionReader) Select(ctx context.Context, actor int, f ConsumptionFilter, now int64) (ConsumptionSelection, error) {
	if f.View == "self" {
		if f.UserID != 0 && f.UserID != actor {
			return ConsumptionSelection{}, ErrConsumptionScope
		}
		f.UserID = actor
	}
	if err := r.authorize(ctx, actor, f); err != nil {
		return ConsumptionSelection{}, err
	}
	s := ConsumptionSelection{Actor: actor, Filter: f, Calendar: []ConsumptionDate{}}
	// At 03:00 yesterday becomes due. A not-yet-due day is not a gap.
	end := min(f.End, consumptionDate(now-dailyReportCloseDelay))
	if end <= f.Start {
		return s, nil
	}
	if r.scheduled {
		var cursor consumptionProgress
		if err := r.db.WithContext(ctx).Select("first_day").Where("id=1").Limit(1).Find(&cursor).Error; err != nil {
			return s, err
		}
		r.first = cursor.FirstDay
	}
	var progress []consumptionDay
	if err := r.db.WithContext(ctx).Select("day,retry_at").Where("day>=? AND day<? AND published_at=0", f.Start, end).Find(&progress).Error; err != nil {
		return s, err
	}
	building := map[int64]consumptionDay{}
	for _, h := range progress {
		building[h.Day] = h
	}
	f.End = end
	gaps, err := r.sourceGaps(ctx, f)
	if err != nil {
		return s, err
	}
	pins, err := r.pins(ctx, f, nil, gaps)
	if err != nil {
		return s, err
	}
	published := map[int64]consumptionPin{}
	for _, p := range pins {
		published[p.Day] = p
	}
	for day := f.Start; day < end; day += billingReportDaySeconds {
		d := ConsumptionDate{Day: day, Status: "not_started"}
		if p, ok := published[day]; ok {
			s.Pins = append(s.Pins, p)
			d.Status = "published"
			d.Gap, d.Restricted = p.Gap, p.Restricted
			d.SourceComplete = p.Complete
			if f.View == "admin" {
				d.Ranges = p.Ranges
			}
			if !p.Restricted && f.TokenID == 0 && f.TokenName == "" && f.Model == "" && f.ChannelID == 0 && f.AddressID == 0 && f.Provider == "" && f.Protocol == "" && f.Host == "" && !f.PendingOnly {
				d.Unassigned = p.Unassigned
			} else if p.Unassigned > 0 {
				d.Gap = true
				d.SourceComplete = false
			}
		} else if h, ok := building[day]; ok {
			d.Status, d.Failed = "building", h.RetryAt > 0
		} else if r.first <= 0 || day < r.first {
			d.Gap = true
		}
		gap := gaps[naturalMonthStartAt(day)]
		if gap.Count > 0 {
			d.Gap = true
			d.SourceGap = "partial"
		}
		s.Calendar = append(s.Calendar, d)
	}
	if f.View == "upstream" && len(s.Pins) > 0 {
		if err := s.selectUpstreamHosts(r.db.WithContext(ctx)); err != nil {
			return ConsumptionSelection{}, err
		}
	}
	return s, nil
}

func (s ConsumptionSelection) days() []int64 {
	days := make([]int64, 0, len(s.Pins))
	for _, p := range s.Pins {
		if !p.Restricted {
			days = append(days, p.Day)
		}
	}
	return days
}

// Reauthorize on every page and before handing off a completed file.
// Previously unpublished days may enter a new job, never an existing one.
func (r ConsumptionReader) Validate(ctx context.Context, actor int, s ConsumptionSelection, delivery bool) error {
	if actor != s.Actor {
		return ErrConsumptionScope
	}
	if err := r.authorize(ctx, actor, s.Filter); err != nil {
		return err
	}
	if len(s.Pins) == 0 {
		if delivery {
			return ErrConsumptionScope
		}
		return nil
	}
	days := make([]int64, 0, len(s.Pins))
	for _, p := range s.Pins {
		if delivery && (p.Restricted || p.OwnershipRisk) {
			return ErrConsumptionScope
		}
		days = append(days, p.Day)
	}
	gaps, err := r.sourceGaps(ctx, s.Filter)
	if err != nil {
		return err
	}
	actual, err := r.pins(ctx, s.Filter, days, gaps)
	if err != nil {
		return err
	}
	if !slices.Equal(actual, s.Pins) {
		return ErrConsumptionChanged
	}
	return nil
}

func (s ConsumptionSelection) factScope(db *gorm.DB, table string) *gorm.DB {
	f := s.Filter
	q := db.Table(table).Where("day IN ?", s.days())
	if table == "consumption_details" && (f.Group == "detail" || f.Group == "dispatch" || f.Dispatch != "") {
		q = q.Joins("LEFT JOIN (SELECT id,business_key FROM consumption_identities) ci ON ci.id=consumption_details.identity_id")
		if f.Dispatch != "" {
			q = q.Where("("+dispatchSQL+")=?", f.Dispatch)
		}
	}
	if f.Host != "" {
		ids := slices.Sorted(maps.Keys(s.Hosts))
		if len(s.Deleted) > 0 {
			q = q.Where("(channel_id IN ? OR (channel_id IN ? AND address_id IN ?))", ids, s.Deleted, s.Addresses)
		} else if len(ids) > 0 {
			q = q.Where("channel_id IN ?", ids)
		} else {
			q = q.Where("1=0")
		}
	}
	if f.UnnamedKey {
		q = q.Where("token_name_id=0")
	}
	if f.PendingOnly {
		if table == "consumption_details" {
			q = q.Where("(waiting & ?)<>0", int64(waitReceipt))
		} else {
			q = q.Where("upstream_pending>0")
		}
	}
	user := "user_id"
	if f.UserID == 0 {
		q = q.Where("NOT EXISTS (SELECT 1 FROM consumption_exceptions risk WHERE risk.day=" + table + ".day AND risk.user_id=" + table + "." + user + " AND risk.level='range' AND risk.reason='ownership')")
	}
	for k, v := range map[string]int64{user: int64(f.UserID), "app_id": int64(f.AppID), "token_id": int64(f.TokenID), "channel_id": int64(f.ChannelID), "address_id": f.AddressID} {
		if v > 0 {
			q = q.Where(k+"=?", v)
		}
	}
	for k, v := range map[string]string{"model_id": f.Model, "token_name_id": f.TokenName, "provider_id": f.Provider, "protocol_id": f.Protocol} {
		if v != "" {
			q = q.Where(k+" IN (?)", db.Model(&consumptionName{}).Select("id").Where("digest=? AND value=?", consumptionDigest(v), v))
		}
	}
	return q
}

func ConsumptionDateText(day int64) string {
	return time.Unix(day, 0).In(billingStatementLocation).Format(time.DateOnly)
}

func (r ConsumptionReader) Read(ctx context.Context, actor int, s ConsumptionSelection, cur ConsumptionCursor, limit int, names *ConsumptionNames) (ConsumptionPage, ConsumptionCursor, error) {
	if limit <= 0 || limit > 1000 || cur.Offset < 0 || cur.Identity < 0 || cur.Day < 0 || names == nil {
		return ConsumptionPage{}, cur, ErrConsumptionScope
	}
	var page ConsumptionPage
	next := cur
	err := executeDailyReportBatch(ctx, func(ctx context.Context) error {
		ctx, cancel := withDailyReportReadDeadline(ctx)
		defer cancel()
		if err := r.Validate(ctx, actor, s, false); err != nil {
			return err
		}
		page.Calendar = slices.Clone(s.Calendar)
		page.Published = len(s.Pins)
		page.Rows = []ConsumptionRow{}
		if len(s.days()) == 0 {
			return nil
		}
		var err error
		db := r.db.WithContext(ctx)
		next, err = s.rows(db, cur, limit, names, &page, r.omitPriceExpression)
		if err != nil {
			return err
		}
		if r.currentCustomerNames && s.Filter.View == "admin" && s.Filter.Group == "rank" {
			if err := fillConsumptionCustomerNames(db, page.Rows); err != nil {
				return err
			}
		}
		return r.Validate(ctx, actor, s, false)
	})
	if err != nil {
		return ConsumptionPage{}, cur, err
	}
	return page, next, nil
}
