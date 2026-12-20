package model

import (
	"slices"
	"strconv"
	"strings"

	"gorm.io/gorm"
)

// Only allow identifiers from the same closed list as consumptionColumns.
func (f ConsumptionFilter) metricColumn() string {
	if f.Metric == "charged_images" {
		return "charged_images"
	}
	if slices.Contains(customerCountNames[:], f.Metric) {
		return "customer_" + f.Metric
	}
	if f.Metric != "calls" && !slices.Contains(CustomerConsumptionMetrics(false), f.Metric) {
		return ""
	}
	return "customer_" + strings.Replace(f.Metric, "write_", "write", 1)
}

func (f ConsumptionFilter) validPresentation() bool {
	if f.Dispatch != "" && f.Dispatch != "regular" && f.Dispatch != "batch" {
		return false
	}
	if (f.Group == "dispatch" || f.Dispatch != "") && ((f.Model == "" && f.Host == "" && f.TokenID == 0) || f.End-f.Start > 62*billingReportDaySeconds) {
		return false
	}
	if (f.Host != "" || f.PendingOnly) && f.View != "upstream" {
		return false
	}
	if f.Host != "" && !validConsumptionHost(f.Host) {
		return false
	}
	if f.Metric == "" {
		if f.CompareFrom != 0 || f.Asc {
			return false
		}
		return f.Order == "" || f.Order == "amount" && f.View != "upstream" && f.UserID > 0 && (f.Group == "model" || f.Group == "day" || f.Group == "key")
	}
	if f.View == "upstream" || f.metricColumn() == "" || (f.Group != "customer" && f.Group != "key" && f.Group != "model") {
		return false
	}
	if f.Group == "key" && f.UserID == 0 {
		return false
	}
	if f.CompareFrom != 0 && (f.View != "admin" || f.CompareFrom <= f.Start || f.CompareFrom >= f.End || f.CompareFrom-f.Start != f.End-f.CompareFrom || consumptionDate(f.CompareFrom) != f.CompareFrom) {
		return false
	}
	return f.Order == "" || f.Order == "delta" && f.CompareFrom != 0
}

// Rank all groups before pagination. For comparisons the exact same authorized
// selection covers both halves. A missing previous value remains NULL.
func (f ConsumptionFilter) ranking(q *gorm.DB, dimensions string) (*gorm.DB, string, string) {
	col := f.metricColumn()
	value := "SUM(" + col + ")"
	calls := "SUM(customer_calls)"
	previous := ""
	if f.CompareFrom > 0 {
		split := strconv.FormatInt(f.CompareFrom, 10)
		value = "SUM(CASE WHEN day >= " + split + " THEN " + col + " END)"
		calls = "SUM(CASE WHEN day >= " + split + " THEN customer_calls END)"
		previous = "SUM(CASE WHEN day < " + split + " THEN " + col + " END)"
	}
	fields := value + " AS " + col
	if f.Metric == "calls" {
		// Keep storage in mixed groups so the same scope in the totals dialog
		// agrees with the ranking. Storage alone cannot earn a call rank.
		q = q.Having(value + ">0")
		if previous == "" {
			for _, metric := range append(CustomerConsumptionMetrics(false), "charged_images") {
				name := (ConsumptionFilter{Metric: metric}).metricColumn()
				fields += ",SUM(" + name + ") AS " + name
			}
		} else {
			q = q.Where("customer_calls>0")
		}
	} else {
		// Calls include all current rows in the group, even if the metric is missing.
		q = q.Having(value + " IS NOT NULL")
		fields += "," + calls + " AS customer_calls"
	}
	if previous != "" {
		fields += "," + previous + " AS previous"
	}
	order := value
	if f.Order == "delta" {
		order = "(" + value + " - " + previous + ")"
	}
	direction := " DESC,"
	if f.Asc {
		direction = " ASC,"
	}
	return q, fields, "CASE WHEN " + order + " IS NULL THEN 1 ELSE 0 END," + order + direction + dimensions
}

type ConsumptionDiscounts struct {
	Count   int64    `json:"count"`
	Min     *float64 `json:"min"`
	Max     *float64 `json:"max"`
	Missing int64    `json:"missing"`
}
type discountGroup struct {
	Day, ModelID, TokenNameID int64
	UserID, AppID, TokenID    int
}

func discountKey(g consumptionDaily) discountGroup {
	return discountGroup{g.Day, g.ModelID, g.TokenNameID, g.UserID, g.AppID, g.TokenID}
}

// The daily projection does not contain the contract snapshot. Resolve only
// groups in the visible page, in the same read budget and publication pins.
func (s ConsumptionSelection) discountGroups(db *gorm.DB, groups []consumptionDaily) (map[discountGroup]*ConsumptionDiscounts, error) {
	result := map[discountGroup]*ConsumptionDiscounts{}
	var dimensions string
	for chunk := range slices.Chunk(groups, 100) {
		q := s.factScope(db, "consumption_details").Where("customer_calls>0 OR customer_token_hours IS NOT NULL")
		var ids []int64
		switch s.Filter.Group {
		case "model":
			dimensions = "model_id"
			for _, g := range chunk {
				ids = append(ids, g.ModelID)
			}
		case "day":
			dimensions = "day"
			for _, g := range chunk {
				ids = append(ids, g.Day)
			}
		case "key":
			dimensions = "user_id,app_id,token_id,token_name_id"
			conditions := db.Session(&gorm.Session{NewDB: true})
			for _, g := range chunk {
				conditions = conditions.Or("app_id=? AND token_id=? AND token_name_id=?", g.AppID, g.TokenID, g.TokenNameID)
			}
			q = q.Where(conditions)
		default:
			return nil, ErrConsumptionScope
		}
		if len(ids) > 0 {
			q = q.Where(dimensions+" IN ?", ids)
		}
		var rows []struct {
			Key  discountGroup        `gorm:"embedded"`
			Info ConsumptionDiscounts `gorm:"embedded"`
		}
		if err := q.Select(dimensions + ",COUNT(DISTINCT contract_ratio) AS count,MIN(contract_ratio) AS min,MAX(contract_ratio) AS max,COUNT(*)-COUNT(contract_ratio) AS missing").Group(dimensions).Scan(&rows).Error; err != nil {
			return nil, err
		}
		for i := range rows {
			result[rows[i].Key] = &rows[i].Info
		}
	}
	return result, nil
}

// A display-only export scope. Never return the persisted selection, revision
// counters, pricing references or the address dictionary to the jobs drawer.
type ConsumptionExportLabel struct {
	StatementScope *CustomerStatementScope `json:"statement_scope,omitempty"`
	View           string                  `json:"view"`
	Model          string                  `json:"model,omitempty"`
	TokenID        int                     `json:"token_id,omitempty"`
	TokenName      string                  `json:"token_name,omitempty"`
	Dispatch       string                  `json:"dispatch,omitempty"`
	Host           string                  `json:"host,omitempty"`
	PendingOnly    bool                    `json:"pending_only,omitempty"`
	Provider       string                  `json:"provider,omitempty"`
	Protocol       string                  `json:"protocol,omitempty"`
	ChannelID      int                     `json:"channel_id,omitempty"`
	AddressID      int64                   `json:"address_id,omitempty"`
}
