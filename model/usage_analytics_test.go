package model

import (
	"testing"

	"gorm.io/gorm"

	"github.com/stretchr/testify/require"
)

// setupUsageAnalyticsTestDB extends the shared reconciliation fixture with the
// token table needed by stable API Key identity lookup.
func setupUsageAnalyticsTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := setupBillingReconciliationTestDB(t)
	require.NoError(t, db.AutoMigrate(&Token{}, &TaskBillingDelivery{}, &BatchJob{}, &BatchJobLine{}))
	return db
}
