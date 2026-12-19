package service

import (
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

var billingServiceTestCounter int64

func setupBillingServiceTestDB(t *testing.T) *gorm.DB {
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	n := atomic.AddInt64(&billingServiceTestCounter, 1)
	dsn := fmt.Sprintf("file:billing_svc_%d_%s?mode=memory&cache=shared", n, strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB, model.LOG_DB = db, db
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.User{}, &model.Channel{}, &model.Task{},
		&model.BillingStatementAudit{}, &model.BillingStatementRetention{}, &model.BillingStatementMaintenance{}))
	require.NoError(t, db.Create(&model.BillingStatementMaintenance{ID: 1, Generation: 1, UpdatedAt: time.Now().Unix()}).Error)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.SetDatabaseTypes(previousMain, previousLog)
		_ = sqlDB.Close()
	})
	return db
}
