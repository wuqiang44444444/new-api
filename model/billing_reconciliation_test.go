package model

import (
	"fmt"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupBillingReconciliationTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	previousDB, previousLogDB := DB, LOG_DB
	previousMainDatabaseType, previousLogDatabaseType := common.MainDatabaseType(), common.LogDatabaseType()
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	DB, LOG_DB = db, db
	require.NoError(t, db.AutoMigrate(&User{}, &Channel{}, &Log{}, &Task{}))

	require.NoError(t, migrateBillingReconciliationDB())
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() {
		DB, LOG_DB = previousDB, previousLogDB
		common.SetDatabaseTypes(previousMainDatabaseType, previousLogDatabaseType)
		_ = sqlDB.Close()
	})
	return db
}

func TestBillingReconciliationUsesFrozenSnapshotPricingBeforeLegacyTopLevelFacts(t *testing.T) {
	parsed := parseBillingReconciliationLog(billingReconciliationLog{
		PromptTokens: 10,
		Other:        `{"contract_applicable":false,"group_ratio":0.5,"admin_info":{"statement_snapshot":{"snapshot_version":1,"billing_mode":"token","provider_model":"provider-model","group_ratio":0.8,"model_ratio":2}}}`,
	})

	require.NotNil(t, parsed.discountRatio)
	assert.InDelta(t, 0.8, *parsed.discountRatio, 0.000001)
	assert.Equal(t, "provider-model", parsed.providerModel)
	assert.Equal(t, BillingReconciliationModeToken, parsed.billingMode)
}

func TestBillingReconciliationClassifiesLegacyBillingFactsWithoutUsage(t *testing.T) {
	tests := []struct {
		name string
		log  billingReconciliationLog
		mode string
	}{
		{
			name: "text ratio is token billing even when a failed request has no usage",
			log:  billingReconciliationLog{Other: `{"request_path":"/v1/responses","model_price":-1,"model_ratio":2.5}`},
			mode: BillingReconciliationModeToken,
		},
		{
			name: "task marker is per call even without a fixed model price",
			log:  billingReconciliationLog{Other: `{"request_path":"/v1/video/generations","is_task":true,"model_price":0}`},
			mode: BillingReconciliationModePerCall,
		},
		{
			name: "legacy midjourney route stays per call when it used ratio fallback",
			log:  billingReconciliationLog{Other: `{"request_path":"/mj/submit/imagine","model_price":-1,"model_ratio":1}`},
			mode: BillingReconciliationModePerCall,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			parsed := parseBillingReconciliationLog(test.log)
			assert.Equal(t, test.mode, parsed.billingMode)
		})
	}
}

func TestUsageLogDetailFilterUsesStableTokenId(t *testing.T) {
	db := setupBillingReconciliationTestDB(t)
	require.NoError(t, db.Create(&[]Log{
		{UserId: 27, CreatedAt: 1100, Type: LogTypeConsume, TokenId: 101, TokenName: "duplicate-name", ModelName: "model"},
		{UserId: 27, CreatedAt: 1200, Type: LogTypeConsume, TokenId: 102, TokenName: "duplicate-name", ModelName: "model"},
	}).Error)

	logs, total, err := GetUserLogs(27, LogFilter{Type: LogTypeUnknown, StartTimestamp: 1000, EndTimestamp: 1500, ModelName: "model", TokenID: 101}, 0, 10)
	require.NoError(t, err)
	assert.EqualValues(t, 1, total)
	require.Len(t, logs, 1)
	assert.Equal(t, 101, logs[0].TokenId)
}
