package model

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"gorm.io/gorm"
)

// ConsumptionCurrencyAmount is the customer-facing display projection.
type ConsumptionCurrencyAmount struct {
	Currency string  `json:"currency"`
	Final    *string `json:"final"`
	Original *string `json:"original"`
	Storage  *string `json:"storage,omitempty"`
}

// The report reader keeps quota internal until the selected delivery formats it.
type ConsumptionAmounts struct {
	Amounts                                 []ConsumptionCurrencyAmount `json:"amounts,omitempty"`
	FinalQuota, OriginalQuota, StorageQuota *int64                      `json:"-"`
	Discounts                               *ConsumptionDiscounts       `json:"discounts,omitempty"`
	Expression                              string                      `json:"expression,omitempty"`
	ContractID                              int64                       `json:"contract_id,omitempty"`
	ContractVersion                         int64                       `json:"contract_version,omitempty"`

	MissingAmount   int64 `json:"missing_amount"`
	MissingOriginal int64 `json:"missing_original"`

	ContractRatio *float64 `json:"contract_ratio,omitempty"`
	GroupRatio    *float64 `json:"group_ratio,omitempty"`
	ChargedImages *int64   `json:"charged_images,omitempty"`
}

type ConsumptionUsage struct {
	Rows         int64                  `json:"rows"`
	Calls        int64                  `json:"calls"`
	MissingUsage int64                  `json:"missing_usage,omitempty"`
	Pending      int64                  `json:"pending"`
	Values       map[string]json.Number `json:"values"`
}

type ConsumptionUpstream struct {
	ReceiptStatus string           `json:"receipt_status,omitempty"`
	ChannelID     int              `json:"channel_id,omitempty"`
	ChannelName   string           `json:"channel_name,omitempty"`
	AddressID     int64            `json:"address_id,omitempty"`
	Host          string           `json:"host,omitempty"`
	Address       string           `json:"address,omitempty"`
	Provider      string           `json:"provider,omitempty"`
	Protocol      string           `json:"protocol,omitempty"`
	FinishedAt    int64            `json:"finished_at,omitempty"`
	Test          bool             `json:"test,omitempty"`
	Paired        int64            `json:"paired"`
	Present       bool             `json:"present"`
	Usage         ConsumptionUsage `json:"usage"`
}

type ConsumptionRow struct {
	Dispatch   string               `json:"dispatch,omitempty"`
	Previous   *float64             `json:"previous,omitempty"`
	After      ConsumptionCursor    `json:"-"`
	Day        int64                `json:"day,omitempty"`
	FinishedAt int64                `json:"finished_at,omitempty"`
	Reference  string               `json:"reference,omitempty"`
	UserID     int                  `json:"user_id,omitempty"`
	AppID      int                  `json:"app_id,omitempty"`
	TokenID    int                  `json:"token_id,omitempty"`
	Customer   string               `json:"customer,omitempty"`
	TokenName  string               `json:"token_name,omitempty"`
	Model      string               `json:"model,omitempty"`
	Mode       string               `json:"mode,omitempty"`
	Unit       string               `json:"unit,omitempty"`
	Usage      *ConsumptionUsage    `json:"usage,omitempty"`
	Charge     *ConsumptionAmounts  `json:"charge,omitempty"`
	Upstream   *ConsumptionUpstream `json:"upstream,omitempty"`
}

type ConsumptionPage struct {
	Dispatches *ConsumptionDispatches `json:"dispatches,omitempty"`
	Snapshot   string                 `json:"snapshot,omitempty"`
	Version    string                 `json:"version,omitempty"`
	Calendar   []ConsumptionDate      `json:"calendar"`
	Published  int                    `json:"published"`
	Active     *int64                 `json:"active,omitempty"`
	Rows       []ConsumptionRow       `json:"rows"`
	More       bool                   `json:"more"`
}

// A cursor is internal to the export job. Interactive pages receive no
// global identity sequence or upstream dictionary positions.
type ConsumptionCursor struct {
	Offset        int
	Day, Identity int64
}

type ConsumptionNames struct{ labels map[int64]string }

func consumptionUsage[T int64 | billedTokens](m consumptionMeterSet[T], rows, pending, missing int64) ConsumptionUsage {
	u := ConsumptionUsage{Rows: rows, Pending: pending, MissingUsage: missing, Calls: m.Calls, Values: map[string]json.Number{}}
	for i, p := range m.tokens() {
		if *p != nil {
			u.Values[consumptionMetricNames[i]] = json.Number(fmt.Sprint(**p))
		}
	}
	for i, p := range m.counts() {
		if *p != nil {
			u.Values[consumptionMetricNames[i+tokenMetricCount]] = json.Number(fmt.Sprint(**p))
		}
	}
	return u
}

func consumptionUpstreamColumns(summary bool) string {
	fields := []string{"upstream_calls"}
	for _, metric := range consumptionMetricNames {
		fields = append(fields, "upstream_"+strings.Replace(metric, "write_", "write", 1))
	}
	if summary {
		fields = append(fields, "upstream_rows", "paired_rows", "upstream_pending", "upstream_missing_usage")
		for i, c := range fields {
			fields[i] = "SUM(" + c + ") AS " + c
		}
	}
	return strings.Join(fields, ",")
}

func (f ConsumptionFilter) consumptionColumns(summary, sqlite bool) string {
	if f.View == "upstream" {
		return consumptionUpstreamColumns(summary)
	}
	var columns []string
	if summary {
		columns = []string{"customer_rows", "pending", "missing_amount", "missing_original", "customer_missing_usage", "final_quota", "storage_quota"}
	}
	for _, name := range customerCountNames {
		columns = append(columns, "customer_"+name)
	}
	columns = append(columns, "charged_images")
	if summary {
		for i, col := range columns {
			columns[i] = "SUM(" + col + ") AS " + col
		}
		original := "original_quota"
		if f.Dispatch != "" {
			original = "report_original_quota"
		}
		columns = append(columns, "SUM("+original+") AS original_quota")
	}
	metrics := append(consumptionMetricNames[:], "calls")
	for i, metric := range metrics {
		col := "customer_" + strings.Replace(metric, "write_", "write", 1)
		if !summary {
			columns = append(columns, col)
			continue
		}
		sum := "SUM(" + col + ")"
		// SQLite returns binary floats for SUM. Read its decimal text
		// for the fractional billed columns, preserving NULL.
		if sqlite && i < tokenMetricCount {
			sum = "CAST(" + sum + " AS TEXT)"
		}
		columns = append(columns, sum+" AS "+col)
	}
	return strings.Join(columns, ",")
}

type consumptionSummary struct {
	Previous *float64
	Daily    consumptionDaily `gorm:"embedded"`
}

func emptyConsumptionDay(day int64) consumptionDaily {
	zero := int64(0)
	return consumptionDaily{Day: day, FinalQuota: &zero, OriginalQuota: &zero}
}

func (s ConsumptionSelection) summaries(db *gorm.DB, offset, limit int) ([]consumptionSummary, *int64, error) {
	f := s.Filter
	upstream := f.View == "upstream"
	// Empty dates need positive coverage evidence before displaying a zero.
	knownEmpty := func(d ConsumptionDate) bool {
		return !upstream && d.Status == "published" && d.SourceComplete && !d.Gap && !d.Restricted && d.Unassigned == 0
	}
	q := s.factScope(db, "consumption_daily")
	if f.Dispatch != "" {
		q = s.dispatchRows(db)
	}
	if !upstream {
		q = q.Where("customer_rows>0")
	} else {
		q = q.Where("upstream_rows>0 OR upstream_pending>0")
	}
	fields := f.consumptionColumns(true, db.Dialector.Name() == "sqlite")
	if !upstream && f.Group == "total" {
		fields += ",CASE WHEN MIN(mode_id)=MAX(mode_id) THEN MIN(mode_id) ELSE 0 END AS mode_id, CASE WHEN MIN(unit_id)=MAX(unit_id) THEN MIN(unit_id) ELSE 0 END AS unit_id"
	}
	dimensions := map[string]string{
		"host_model": "provider_id", "day": "day", "model": "model_id", "key": "user_id,app_id,token_id,token_name_id",
		"customer": "user_id", "rank": "user_id", "channel": "channel_id,address_id", "provider": "channel_id,address_id,provider_id,protocol_id",
	}[f.Group]
	if f.PendingOnly {
		fields = "SUM(upstream_pending) AS upstream_pending"
	}
	orderByAmount := !upstream && f.Metric == "" && (f.Group == "rank" || f.Order == "amount")
	if dimensions != "" {
		order := dimensions
		if f.Metric != "" {
			q, fields, order = f.ranking(q, dimensions)
		}
		if f.Group == "model" && (f.Order == "amount" || f.Metric != "" && f.CompareFrom == 0) {
			fields += ",CASE WHEN MIN(mode_id)=MAX(mode_id) THEN MIN(mode_id) ELSE 0 END AS mode_id, CASE WHEN MIN(unit_id)=MAX(unit_id) THEN MIN(unit_id) ELSE 0 END AS unit_id"
		}
		if f.Group == "rank" || f.Group == "customer" {
			fields += ",CASE WHEN MIN(NULLIF(customer_name_id,0))=MAX(customer_name_id) THEN MAX(customer_name_id) ELSE 0 END AS customer_name_id"
		}
		if orderByAmount {
			order = "CASE WHEN SUM(final_quota) IS NULL THEN 1 ELSE 0 END,SUM(final_quota) DESC," + dimensions
		}
		q = q.Group(dimensions).Order(order)
		fields = dimensions + "," + fields
	} else {
		var total struct {
			ConsumptionDaily consumptionDaily `gorm:"embedded"`
			Active           int64
		}
		if err := q.Select(fields + ",COUNT(DISTINCT CASE WHEN customer_rows>0 THEN user_id END) AS active").Scan(&total).Error; err != nil {
			return nil, nil, err
		}
		if total.ConsumptionDaily.CustomerRows == 0 && total.ConsumptionDaily.UpstreamRows == 0 && total.ConsumptionDaily.UpstreamPending == 0 {
			// A partial period reports the subtotal of its published days.
			known := false
			for _, d := range s.Calendar {
				if d.Status != "published" {
					continue
				}
				if !knownEmpty(d) {
					return nil, nil, nil
				}
				known = true
			}
			if !known {
				return nil, nil, nil
			}
			total.ConsumptionDaily = emptyConsumptionDay(0)
		}
		groups := []consumptionSummary{{Daily: total.ConsumptionDaily}}
		return groups, &total.Active, nil
	}
	var groups []consumptionSummary
	q = q.Select(fields)
	// At most one aggregate per requested date. Paginate after merging
	// known empty dates, without creating any persisted placeholder.
	mergeDates := f.Group == "day" && f.UserID > 0 && !upstream
	if !mergeDates {
		q = q.Offset(offset).Limit(limit + 1)
	}
	if err := q.Scan(&groups).Error; err != nil {
		return nil, nil, err
	}
	if mergeDates {
		byDay := map[int64]consumptionSummary{}
		for _, g := range groups {
			byDay[g.Daily.Day] = g
		}
		groups = groups[:0]
		for _, d := range s.Calendar {
			if g, ok := byDay[d.Day]; ok {
				groups = append(groups, g)
			} else if knownEmpty(d) {
				groups = append(groups, consumptionSummary{Daily: emptyConsumptionDay(d.Day)})
			}
		}
	}
	if mergeDates && orderByAmount {
		slices.SortStableFunc(groups, func(a, b consumptionSummary) int {
			x, y := a.Daily.FinalQuota, b.Daily.FinalQuota
			switch {
			case x == nil && y == nil:
				return 0
			case x == nil:
				return 1
			case y == nil:
				return -1
			default:
				return cmp.Compare(*y, *x)
			}
		})
	}
	if mergeDates {
		groups = groups[min(offset, len(groups)):]
	}
	return groups, nil, nil
}

type consumptionDetailResult struct {
	Detail   consumptionDetail `gorm:"embedded"`
	Dispatch string
}

func (s ConsumptionSelection) details(db *gorm.DB, cur ConsumptionCursor, limit int) ([]consumptionDetailResult, error) {
	upstream := s.Filter.View == "upstream"
	fields := dispatchSQL + " AS dispatch,day,identity_id,user_id,waiting,"
	q := s.factScope(db, "consumption_details")
	if upstream {
		fields += "customer_calls,customer_token_hours,model_id,channel_id,address_id,provider_id,protocol_id,upstream_finished_at,test,receipt_included," + consumptionUpstreamColumns(false)
		q = q.Where(upstreamDetailCondition, int64(waitReceipt))
	} else {
		fields += "app_id,token_id,customer_name_id,token_name_id,model_id,mode_id,unit_id,finished_at,pricing_snapshot_id,contract_id,contract_version,group_ratio,contract_ratio,final_quota,original_quota," + s.Filter.consumptionColumns(false, false)
		q = q.Where("customer_calls>0 OR customer_token_hours IS NOT NULL")
	}
	if cur.Day != 0 {
		q = q.Where("(day,identity_id)>(?,?)", cur.Day, cur.Identity)
	} else {
		q = q.Offset(cur.Offset)
	}
	var rows []consumptionDetailResult
	err := q.Select(fields).Order("day,identity_id").Limit(limit + 1).Find(&rows).Error
	return rows, err
}

// Close each result set before loading names. A cache belongs to one
// authorized export only. A miss always uses the same batched lookup.
func (n *ConsumptionNames) resolve(db *gorm.DB, groups []consumptionDaily) (map[int64]string, map[int64]string, error) {
	labels, addresses := map[int64]string{}, map[int64]string{}
	var ids, urls []int64
	for _, g := range groups {
		for _, id := range []int64{g.CustomerNameID, g.TokenNameID, g.ModelID, g.ModeID, g.UnitID, g.ProviderID, g.ProtocolID} {
			if id == 0 {
				continue
			}
			if _, seen := labels[id]; seen {
				continue
			}
			label, ok := n.labels[id]
			labels[id] = label
			if !ok {
				ids = append(ids, id)
			}
		}
		if _, ok := addresses[g.AddressID]; g.AddressID != 0 && !ok {
			urls = append(urls, g.AddressID)
			addresses[g.AddressID] = ""
		}
	}
	if n.labels == nil {
		n.labels = map[int64]string{}
	}
	for batch := range slices.Chunk(ids, 500) {
		var names []consumptionName
		if err := db.Select("id,value").Where("id IN ?", batch).Find(&names).Error; err != nil {
			return nil, nil, err
		}
		if len(names) != len(batch) {
			return nil, nil, errConsumptionConflict
		}
		for _, name := range names {
			labels[name.ID] = name.Value
			if len(n.labels) < 500 && len(name.Value) <= MaxProviderURLGroupNameLength {
				n.labels[name.ID] = name.Value
			}
		}
	}
	for batch := range slices.Chunk(urls, 500) {
		var rows []ProviderURLGroupDisplayName
		if err := db.Select("id,url_key").Where("id IN ?", batch).Find(&rows).Error; err != nil {
			return nil, nil, err
		}
		if len(rows) != len(batch) {
			return nil, nil, errConsumptionConflict
		}
		for _, row := range rows {
			if validBillingURLGroupKey(row.URLKey) {
				addresses[row.Id] = row.URLKey
			}
		}
	}
	return labels, addresses, nil
}

func consumptionReference(user int, day, identity int64) string {
	return consumptionDigest(fmt.Sprintf("%d/%d/%d", user, day, identity))[:20]
}

func (s ConsumptionSelection) rows(db *gorm.DB, cur ConsumptionCursor, limit int, names *ConsumptionNames, page *ConsumptionPage, omitPriceExpression bool) (ConsumptionCursor, error) {
	var summaries []consumptionSummary
	var lines []consumptionDetailResult
	if s.Filter.Group == "dispatch" {
		page.Dispatches = &ConsumptionDispatches{}
		return cur, s.dispatches(db, page.Dispatches)
	}
	var groups []consumptionDaily
	var err error
	if s.Filter.Group == "detail" {
		lines, err = s.details(db, cur, limit)
		if err != nil {
			return cur, err
		}
		for _, result := range lines {
			l := result.Detail
			g := l.Group.daily(l.Day)
			if err := g.apply(consumptionDetail{}, l); err != nil {
				return cur, err
			}
			groups = append(groups, g)
		}
	} else {
		summaries, page.Active, err = s.summaries(db, cur.Offset, limit)
		for _, g := range summaries {
			groups = append(groups, g.Daily)
		}
		if err != nil {
			return cur, err
		}
	}
	if len(groups) > limit {
		page.More = true
		groups = groups[:limit]
	}
	var discounts map[discountGroup]*ConsumptionDiscounts
	if s.Filter.Order == "amount" && len(groups) > 0 && (s.Filter.Group == "model" || s.Filter.Model != "") {
		discounts, err = s.discountGroups(db, groups)
		if err != nil {
			return cur, err
		}
	}
	prices := map[int64]string{}
	if !omitPriceExpression && len(lines) > 0 && s.Filter.View != "upstream" {
		var ids []int64
		for _, result := range lines[:len(groups)] {
			l := result.Detail
			if l.PricingSnapshotID != nil {
				ids = append(ids, *l.PricingSnapshotID)
			}
		}
		for batch := range slices.Chunk(ids, 500) {
			var snapshots []consumptionPricingSnapshot
			if err := db.Select("id,expression").Where("id IN ?", batch).Find(&snapshots).Error; err != nil {
				return cur, err
			}
			for _, snap := range snapshots {
				prices[snap.ID] = snap.Expression
			}
		}
	}
	labels, addresses, err := names.resolve(db, groups)
	if err != nil {
		return cur, err
	}
	for i, g := range groups {
		row := ConsumptionRow{Day: g.Day, UserID: g.UserID, AppID: g.AppID, TokenID: g.TokenID, Customer: labels[g.CustomerNameID], TokenName: labels[g.TokenNameID], Model: labels[g.ModelID], Mode: labels[g.ModeID], Unit: labels[g.UnitID]}
		if s.Filter.View != "upstream" {
			usage := consumptionUsage(g.Customer, g.CustomerRows, g.Pending, g.CustomerMissingUsage)
			for i, ptr := range g.Usage.fields() {
				if *ptr != nil {
					usage.Values[customerCountNames[i]] = json.Number(fmt.Sprint(**ptr))
				}
			}
			row.Usage = &usage
			row.Charge = &ConsumptionAmounts{ChargedImages: g.ChargedImages, MissingAmount: g.MissingAmount, MissingOriginal: g.MissingOriginal, FinalQuota: g.FinalQuota, OriginalQuota: g.OriginalQuota, StorageQuota: g.StorageQuota}
		}
		if len(summaries) > 0 {
			row.Previous = summaries[i].Previous
		}
		if discounts != nil && row.Charge != nil {
			row.Charge.Discounts = discounts[discountKey(g)]
		}
		if s.Filter.View == "upstream" {
			host, exists := s.Hosts[g.ChannelID]
			if g.ChannelID == 0 {
				host = s.Filter.Host
			} else if !exists {
				host = ConsumptionHost(addresses[g.AddressID])
			}
			row.Upstream = &ConsumptionUpstream{Host: host, Present: g.UpstreamRows > 0, ChannelID: g.ChannelID, ChannelName: s.channelNames[g.ChannelID], AddressID: g.AddressID, Address: addresses[g.AddressID], Provider: labels[g.ProviderID], Protocol: labels[g.ProtocolID], Test: g.Test, Paired: g.PairedRows, Usage: consumptionUsage(g.Upstream, g.UpstreamRows, g.UpstreamPending, g.UpstreamMissingUsage)}
		}
		if len(lines) > 0 {
			l := lines[i].Detail
			row.Dispatch = lines[i].Dispatch
			row.Reference = consumptionReference(g.UserID, l.Day, l.IdentityID)
			if row.Charge != nil {
				row.FinishedAt = l.FinishedAt
				row.Charge.FinalQuota, row.Charge.OriginalQuota = l.FinalQuota, l.reportOriginalQuota()
				if l.Customer.TokenHours != nil {
					row.Charge.StorageQuota = l.FinalQuota
				}
				row.Charge.MissingAmount = countChange(false, l.FinalQuota == nil)
				row.Charge.MissingOriginal = countChange(false, row.Charge.OriginalQuota == nil)
				row.Charge.ContractID, row.Charge.ContractVersion = l.ContractID, l.ContractVersion
				if !omitPriceExpression && l.PricingSnapshotID != nil {
					expr, ok := prices[*l.PricingSnapshotID]
					if !ok {
						return cur, errConsumptionEvidence
					}
					row.Charge.Expression = expr
				}
				row.Charge.ContractRatio, row.Charge.GroupRatio = l.ContractRatio, l.GroupRatio
			}
			if row.Upstream != nil {
				row.Upstream.FinishedAt = l.UpstreamFinishedAt
				if l.Waiting&waitReceipt != 0 {
					row.Upstream.ReceiptStatus = "pending"
				} else if l.ReceiptIncluded {
					row.Upstream.ReceiptStatus = "included"
				}
			}
			cur.Day, cur.Identity = l.Day, l.IdentityID
		}
		cur.Offset++
		row.After = cur
		page.Rows = append(page.Rows, row)
	}
	return cur, nil
}

func ConsumptionMetrics() [meterWidth]string { return consumptionMetricNames }
