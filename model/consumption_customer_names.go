package model

import (
	"slices"
	"strings"

	"gorm.io/gorm"
)

// Resolve only customers in the authorized page. If an account is missing,
// retain the name already available from consumption history.
func fillConsumptionCustomerNames(db *gorm.DB, rows []ConsumptionRow) error {
	ids := make([]int, 0, len(rows))
	for _, row := range rows {
		if row.UserID > 0 {
			ids = append(ids, row.UserID)
		}
	}
	names := make(map[int]string, len(ids))
	for batch := range slices.Chunk(ids, 500) {
		var users []User
		if err := db.Unscoped().Select("id", "display_name", "username").Where("id IN ?", batch).Find(&users).Error; err != nil {
			return err
		}
		for _, user := range users {
			name := strings.TrimSpace(user.DisplayName)
			if name == "" {
				name = strings.TrimSpace(user.Username)
			}
			names[user.Id] = name
		}
	}
	for i, row := range rows {
		if name := names[row.UserID]; name != "" {
			rows[i].Customer = name
		}
	}
	return nil
}
