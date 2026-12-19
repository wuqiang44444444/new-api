package model

import (
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupBillingReportTest(t *testing.T) (*gorm.DB, int64, int64) {
	t.Helper()
	var db *gorm.DB
	if os.Getenv("TEST_BILLING_REPORT_DSN") == "" {
		db = setupUsageAnalyticsTestDB(t)
	} else {
		// Optional integration fixture. The DSN must point to a dedicated empty DB.
		priorDB, priorLog := DB, LOG_DB
		priorMainType, priorLogType := common.MainDatabaseType(), common.LogDatabaseType()
		testDB, kind, err := chooseDB("TEST_BILLING_REPORT_DSN", false)
		require.NoError(t, err)
		sqlDB, err := testDB.DB()
		require.NoError(t, err)
		t.Cleanup(func() {
			DB, LOG_DB = priorDB, priorLog
			common.SetDatabaseTypes(priorMainType, priorLogType)
			_ = sqlDB.Close()
		})
		DB, LOG_DB, db = testDB, testDB, testDB
		common.SetDatabaseTypes(kind, kind)
		if kind == common.DatabaseTypePostgreSQL {
			// Never reset a caller-provided database. Repeated runs require a fresh target.
			var occupied bool
			require.NoError(t, db.Raw(`SELECT EXISTS(
 SELECT FROM pg_namespace n WHERE
 (n.nspname NOT IN ('public','information_schema') AND left(n.nspname,3)<>'pg_')
 OR (n.nspname='public' AND EXISTS (SELECT FROM pg_class c WHERE c.relnamespace=n.oid))
)`).Scan(&occupied).Error)
			require.False(t, occupied, "requires an empty disposable database")
		}
		require.NoError(t, db.AutoMigrate(&User{}, &Token{}, &Channel{}, &Log{}, &Task{}, &TaskBillingDelivery{}, &BatchJob{}))
		require.NoError(t, migrateBillingReconciliationDB())
	}

	require.NoError(t, db.AutoMigrate(&SystemTask{}, &SystemTaskLock{}, &ArkPrefixCache{}, &ArkPrefixCacheHour{}, &UpstreamUsageBinding{}, &UpstreamUsageReceipt{}))
	now := time.Now().In(UsageAnalyticsZone()).AddDate(0, -2, 0)
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	require.NoError(t, db.Create(&SystemTaskLock{Type: UsageReportTaskType, TaskID: "billing-test", LockedBy: "runner", LockedUntil: common.GetTimestamp() + 60}).Error)
	require.NoError(t, db.Create(&User{Id: 7, Username: "billing-customer"}).Error)
	return db, month.Unix(), month.AddDate(0, 1, 0).Unix() - 1
}
