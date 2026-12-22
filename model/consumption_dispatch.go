package model

import (
	"fmt"
	"strings"

	"gorm.io/gorm"
)

// The identity is the frozen, JSON-encoded business key. Keep opaque job
// and request identifiers inside the query, including for admin exports.
const dispatchSQL = `CASE WHEN ci.business_key LIKE '["batch",%' THEN 'batch'
 WHEN ci.business_key LIKE '["sync",%' OR ci.business_key LIKE '["task",%' OR ci.business_key LIKE '["session",%' OR ci.business_key LIKE '["test",%' THEN 'regular'
 WHEN ci.business_key LIKE '["storage",%' THEN 'storage' END`

type ConsumptionDispatches struct {
	Batch   int64 `json:"batch"`
	Regular int64 `json:"regular"`
	Batches int64 `json:"batches"`
}

const upstreamDetailCondition = "upstream_calls>0 OR upstream_token_hours IS NOT NULL OR (waiting & ?)<>0"

func (s ConsumptionSelection) dispatches(db *gorm.DB, counts *ConsumptionDispatches) error {
	job := "json_extract(ci.business_key,'$[1]')"
	switch db.Dialector.Name() {
	case "postgres":
		job = "(ci.business_key::json ->> 1)"
	case "mysql":
		job = "BINARY JSON_UNQUOTE(JSON_EXTRACT(ci.business_key,'$[1]'))"
	}
	q := s.factScope(db, "consumption_details")
	if s.Filter.View != "upstream" {
		q = q.Where("customer_calls>0")
	} else {
		q = q.Where("upstream_calls>0")
	}
	return q.Select("COUNT(CASE WHEN (" + dispatchSQL + ")='batch' THEN 1 END) AS batch, COUNT(CASE WHEN (" + dispatchSQL + ")='regular' THEN 1 END) AS regular, COUNT(DISTINCT CASE WHEN (" + dispatchSQL + ")='batch' THEN " + job + " END) AS batches").Scan(counts).Error
}

// Dispatch isn't a daily dimension. Only the explicitly narrowed dispatch
// view projects the selected detail rows into the same additive columns.
func (s ConsumptionSelection) dispatchRows(db *gorm.DB) *gorm.DB {
	const customer = "(customer_calls>0 OR customer_token_hours IS NOT NULL)"
	const upstream = "(upstream_calls>0 OR upstream_token_hours IS NOT NULL)"
	missing := func(side string) string {
		terms := []string{side + "_calls>0"}
		for _, m := range consumptionMetricNames {
			terms = append(terms, side+"_"+strings.Replace(m, "write_", "write", 1)+" IS NULL")
		}
		if side == "customer" {
			for _, name := range customerCountNames {
				terms = append(terms, "customer_"+name+" IS NULL")
			}
		}
		return strings.Join(terms, " AND ")
	}
	fields := []string{"consumption_details.*", "COALESCE(original_quota, final_quota) AS report_original_quota", "CASE WHEN customer_token_hours IS NOT NULL THEN final_quota END AS storage_quota"}
	for _, field := range []struct{ name, condition string }{
		{"customer_rows", customer}, {"upstream_rows", upstream}, {"paired_rows", customer + " AND " + upstream},
		{"pending", fmt.Sprintf("(waiting & %d)<>0", waitSettlement)}, {"upstream_pending", fmt.Sprintf("(waiting & %d)<>0", waitReceipt)},
		{"missing_amount", customer + " AND final_quota IS NULL"}, {"missing_original", customer + " AND original_quota IS NULL AND final_quota IS NULL"},
		{"customer_missing_usage", missing("customer") + " AND charged_images IS NULL"}, {"upstream_missing_usage", missing("upstream")},
	} {
		fields = append(fields, "CASE WHEN "+field.condition+" THEN 1 ELSE 0 END AS "+field.name)
	}
	scoped := s.factScope(db, "consumption_details").Select(strings.Join(fields, ","))
	return db.Table("(?) AS filtered", scoped)
}
