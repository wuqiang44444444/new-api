package model

import (
	"gorm.io/gorm"
)

// billingReportDayPart is a batch of detail lines appended to a published
// billing day after its base build (ADR-0026). Readers merge a published part
// with its base generation; it is never a head and is retired with its base.
// An unpublished part is an interrupted append and is cleaned after an hour.
type billingReportDayPart struct {
	Generation     string `gorm:"size:32;primaryKey"`
	BaseGeneration string `gorm:"size:32;not null;index"`
	Start          int64  `gorm:"index"`
	CreatedAt      int64
}

func billingReportPartsOf(db *gorm.DB, bases []string) (map[string][]string, error) {
	return billingReportPartsForCustomer(db, bases, 0)
}

// A customer export depends only on parts that contribute to this customer.
func billingReportPartsForCustomer(db *gorm.DB, bases []string, userID int) (map[string][]string, error) {
	parts := make(map[string][]string)
	if len(bases) == 0 {
		return parts, nil
	}
	var rows []billingReportDayPart
	// Callers may pass a scoped query, for example the locked head selection.
	query := db.Session(&gorm.Session{NewDB: true}).Model(&billingReportDayPart{}).Select("billing_report_day_parts.generation, billing_report_day_parts.base_generation").
		Joins("JOIN billing_report_generations g ON g.id = billing_report_day_parts.generation").
		Where("billing_report_day_parts.base_generation IN ? AND g.published = ?", bases, true)
	if userID > 0 {
		query = query.Joins("JOIN billing_report_customer_days d ON d.generation=g.id AND d.user_id=?", userID)
	}
	if err := query.Order("billing_report_day_parts.created_at, billing_report_day_parts.generation").Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		parts[row.BaseGeneration] = append(parts[row.BaseGeneration], row.Generation)
	}
	return parts, nil
}

// billingDayGenerations lists the base generation and its appended parts.
func billingDayGenerations(db *gorm.DB, base string) ([]string, error) {
	parts, err := billingReportPartsOf(db, []string{base})
	if err != nil {
		return nil, err
	}
	return append([]string{base}, parts[base]...), nil
}
