package model

import "gorm.io/gorm"

func publishedConsumption(tx *gorm.DB, day int64) *gorm.DB {
	return tx.Where("day = ? AND EXISTS (SELECT 1 FROM consumption_days WHERE day = ? AND published_at > 0)", day, day)
}

// Strict verification never creates a missing leaf on a subsequent install.
func installConsumptionSchema(db *gorm.DB, first, last int64) error {
	return prepareConsumptionSchema(db, first, last, false)
}
