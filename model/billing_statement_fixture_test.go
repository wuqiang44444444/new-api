package model

import (
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

var billingStatementTestCounter int64

// setupBillingStatementTestDB 建立独立库并接线报表维护与来源缺口迁移。
func setupBillingStatementTestDB(t *testing.T) *gorm.DB {
	previousOptions := common.OptionMap
	common.OptionMap = map[string]string{}
	t.Cleanup(func() { common.OptionMap = previousOptions })
	previousDB, previousLogDB := DB, LOG_DB
	previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	n := atomic.AddInt64(&billingStatementTestCounter, 1)
	dsn := fmt.Sprintf("file:bst_%d_%s?mode=memory&cache=shared", n, strings.ReplaceAll(t.Name(), "/", "_"))
	var db *gorm.DB
	var err error
	switch dialect := os.Getenv("TEST_BILLING_STATEMENT_DIALECT"); dialect {
	case "":
		db, err = gorm.Open(sqlite.Open(dsn), &gorm.Config{})
		require.NoError(t, err)
	case "mysql", "postgres":
		db = setupBillingStatementServerDB(t, dialect)
		databaseType := common.DatabaseTypeMySQL
		if dialect == "postgres" {
			databaseType = common.DatabaseTypePostgreSQL
		}
		common.SetDatabaseTypes(databaseType, databaseType)
	default:
		t.Fatalf("unsupported test database: %s", dialect)
	}
	initCol()
	DB, LOG_DB = db, db
	require.NoError(t, migrateBillingEvidenceDB())

	require.NoError(t, db.AutoMigrate(&Option{}, &Log{}, &ArkPrefixCache{}, &ArkPrefixCacheHour{}))
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() {
		DB, LOG_DB = previousDB, previousLogDB
		common.SetDatabaseTypes(previousMain, previousLog)
		initCol()
		_ = sqlDB.Close()
	})
	return db
}
