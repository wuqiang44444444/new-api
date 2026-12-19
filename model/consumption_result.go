package model

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"gorm.io/gorm"
)

// This allowlist is shared by all readers. Neither raw facts nor price
// references belong to the transport contract.
type ConsumptionAmounts struct {
	Expression      string `json:"expression,omitempty"`
	ContractID      int64  `json:"contract_id,omitempty"`
	ContractVersion int64  `json:"contract_version,omitempty"`
	Original        *int64 `json:"original"`

	Final           *int64 `json:"final"`
	MissingAmount   int64  `json:"missing_amount"`
	MissingOriginal int64  `json:"missing_original"`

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
	AddressID     int64            `json:"address_id,omitempty"`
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
	Version   string            `json:"version,omitempty"`
	Calendar  []ConsumptionDate `json:"calendar"`
	Published int               `json:"published"`
	Active    *int64            `json:"active,omitempty"`
	Rows      []ConsumptionRow  `json:"rows"`
	More      bool              `json:"more"`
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

func consumptionColumns(upstream, summary, sqlite bool) string {
	var columns []string
	if summary {
		columns = []string{"customer_rows", "pending", "missing_amount", "missing_original", "customer_missing_usage"}
	}
	columns = append(columns, "original_quota", "final_quota", "charged_images")
	sides := []string{"customer"}
	if upstream {
		sides = append(sides, "upstream")
		if summary {
			columns = append(columns, "upstream_rows", "paired_rows", "upstream_pending", "upstream_missing_usage")
		}
	}
	if summary {
		for i, col := range columns {
			columns[i] = "SUM(" + col + ") AS " + col
		}
	}
	metrics := append(consumptionMetricNames[:], "calls")
	for _, side := range sides {
		for i, metric := range metrics {
			col := side + "_" + strings.Replace(metric, "write_", "write", 1)
			if !summary {
				columns = append(columns, col)
				continue
			}
			sum := "SUM(" + col + ")"
			// SQLite returns binary floats for SUM. Read its decimal text
			// for the fractional billed columns, preserving NULL.
			if sqlite && side == "customer" && i < tokenMetricCount {
				sum = "CAST(" + sum + " AS TEXT)"
			}
			columns = append(columns, sum+" AS "+col)
		}
	}
	return strings.Join(columns, ",")
}

type consumptionSummary struct {
	Daily consumptionDaily `gorm:"embedded"`
}

func emptyConsumptionDay(day int64) consumptionDaily {
	zero := int64(0)
	return consumptionDaily{Day: day, FinalQuota: &zero, OriginalQuota: &zero}
}

func (s ConsumptionSelection) summaries(db *gorm.DB, offset, limit int) ([]consumptionSummary, *int64, error) {
	f := s.Filter
	upstream := f.View == "upstream"
	// A published customer day without a range issue and without rows is zero.
	knownEmpty := func(d ConsumptionDate) bool {
		return !upstream && d.Status == "published" && !d.Gap && !d.Restricted && d.Unassigned == 0
	}
	q := s.factScope(db, "consumption_daily")
	if !upstream {
		q = q.Where("customer_rows>0")
	}
	fields := consumptionColumns(upstream, true, db.Dialector.Name() == "sqlite")
	dimensions := map[string]string{
		"day": "day", "model": "model_id", "key": "user_id,app_id,token_id,token_name_id",
		"customer": "user_id", "rank": "user_id", "channel": "channel_id,address_id", "provider": "channel_id,address_id,provider_id,protocol_id",
	}[f.Group]
	if dimensions != "" {
		order := dimensions
		if f.Group == "rank" || f.Group == "customer" {
			fields += ",CASE WHEN MIN(NULLIF(customer_name_id,0))=MAX(customer_name_id) THEN MAX(customer_name_id) ELSE 0 END AS customer_name_id"
		}
		if f.Group == "rank" {
			order = "CASE WHEN SUM(final_quota) IS NULL THEN 1 ELSE 0 END,SUM(final_quota) DESC,user_id"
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
		if total.ConsumptionDaily.CustomerRows == 0 && total.ConsumptionDaily.UpstreamRows == 0 {
			for _, d := range s.Calendar {
				if !knownEmpty(d) {
					return nil, nil, nil
				}
			}
			total.ConsumptionDaily = emptyConsumptionDay(0)
		}
		return []consumptionSummary{{Daily: total.ConsumptionDaily}}, &total.Active, nil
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
		groups = groups[min(offset, len(groups)):]
	}
	return groups, nil, nil
}

func (s ConsumptionSelection) details(db *gorm.DB, cur ConsumptionCursor, limit int) ([]consumptionDetail, error) {
	upstream := s.Filter.View == "upstream"
	fields := "day,identity_id,user_id,app_id,token_id,customer_name_id,token_name_id,model_id,mode_id,unit_id,finished_at,pricing_snapshot_id,contract_id,contract_version,waiting,group_ratio,contract_ratio," + consumptionColumns(upstream, false, false)
	q := s.factScope(db, "consumption_details")
	if upstream {
		fields += ",channel_id,address_id,provider_id,protocol_id,upstream_finished_at,test,receipt_included"
	} else {
		q = q.Where("customer_calls>0 OR customer_token_hours IS NOT NULL")
	}
	if cur.Day != 0 {
		q = q.Where("(day,identity_id)>(?,?)", cur.Day, cur.Identity)
	} else {
		q = q.Offset(cur.Offset)
	}
	var rows []consumptionDetail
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

func (s ConsumptionSelection) rows(db *gorm.DB, cur ConsumptionCursor, limit int, names *ConsumptionNames, page *ConsumptionPage) (ConsumptionCursor, error) {
	var summaries []consumptionSummary
	var lines []consumptionDetail
	var groups []consumptionDaily
	var err error
	if s.Filter.Group == "detail" {
		lines, err = s.details(db, cur, limit)
		if err != nil {
			return cur, err
		}
		for _, l := range lines {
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
	prices := map[int64]string{}
	if len(lines) > 0 {
		var ids []int64
		for _, l := range lines[:len(groups)] {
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
		if g.CustomerRows > 0 || s.Filter.View != "upstream" {
			usage := consumptionUsage(g.Customer, g.CustomerRows, g.Pending, g.CustomerMissingUsage)
			row.Usage = &usage
			row.Charge = &ConsumptionAmounts{Original: g.OriginalQuota, Final: g.FinalQuota, ChargedImages: g.ChargedImages, MissingAmount: g.MissingAmount, MissingOriginal: g.MissingOriginal}
		}
		if s.Filter.View == "upstream" {
			row.Upstream = &ConsumptionUpstream{Present: g.UpstreamRows > 0, ChannelID: g.ChannelID, AddressID: g.AddressID, Address: addresses[g.AddressID], Provider: labels[g.ProviderID], Protocol: labels[g.ProtocolID], Test: g.Test, Paired: g.PairedRows, Usage: consumptionUsage(g.Upstream, g.UpstreamRows, g.UpstreamPending, g.UpstreamMissingUsage)}
		}
		if len(lines) > 0 {
			l := lines[i]
			row.Reference = consumptionReference(g.UserID, l.Day, l.IdentityID)
			if row.Charge != nil {
				row.FinishedAt = l.FinishedAt
				row.Charge.ContractID, row.Charge.ContractVersion = l.ContractID, l.ContractVersion
				if l.PricingSnapshotID != nil {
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
