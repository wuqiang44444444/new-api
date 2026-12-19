package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCustomerSettlementScopeKeepsUnmarkedFreeAndRefundRecords(t *testing.T) {
	db := setupBillingReconciliationTestDB(t)
	logs := []Log{
		{Type: LogTypeConsume, TokenName: "模型测试", Content: "ordinary request"},
		{Type: LogTypeConsume, TokenName: "playground-default", Content: "模型测试"},
		{Type: LogTypeConsume},
		{Type: LogTypeRefund, TokenName: "模型测试", Content: "模型测试", Quota: 5},
		{Type: LogTypeConsume, TokenName: "Model test", Content: "模型测试"},
		{Type: LogTypeConsume, TokenName: "Model test", Content: "ordinary request"},
		{Type: LogTypeRefund, TokenName: "Model test", Content: "Model test", Quota: 5},
	}
	require.NoError(t, db.Create(&logs).Error)
	// Nullable historical fields must not disappear through SQL's NOT(NULL).
	require.NoError(t, db.Model(&Log{}).Where("id = ?", logs[2].Id).Updates(map[string]any{"token_name": nil, "content": nil}).Error)
	var got []Log
	require.NoError(t, db.Scopes(customerSettlementLogs).Order("id").Find(&got).Error)
	require.Len(t, got, len(logs))
	for i := range logs {
		assert.Equal(t, logs[i].Id, got[i].Id)
	}
}
