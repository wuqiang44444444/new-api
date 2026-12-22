package service

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAppendBillingStatementSnapshotIsAdminOnlyAndFrozen(t *testing.T) {
	other := model.NewLogOther()
	other.SetPublic("model_price", 0.25)
	other.SetPublic("group_ratio", 0.8)
	other.SetPublic("contract_discount", "0.5")
	other.SetPublic("contract_version", 4)
	other.SetPublic("completion_ratio", 2.0)
	relayInfo := &relaycommon.RelayInfo{OriginModelName: "customer-model", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "provider-model"}}

	appendBillingStatementSnapshot(relayInfo, other)

	values := other.Snapshot()
	_, exposedAtTopLevel := values["statement_snapshot"]
	assert.False(t, exposedAtTopLevel)
	adminInfo, ok := values["admin_info"].(map[string]interface{})
	require.True(t, ok)
	snapshot, ok := adminInfo["statement_snapshot"].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, "provider-model", snapshot["provider_model"])
	assert.Equal(t, "per_call", snapshot["billing_mode"])
	assert.Equal(t, 1, snapshot["snapshot_version"])
	assert.Equal(t, 0.8, snapshot["group_ratio"])
	assert.Equal(t, "0.5", snapshot["contract_discount"])
	assert.Equal(t, 4, snapshot["contract_version"])
	assert.Equal(t, 2.0, snapshot["completion_ratio"])
	assert.Equal(t, common.QuotaPerUnit, snapshot["quota_per_unit"])

}

func TestAppendBillingStatementSnapshotFallsBackToOriginIdentity(t *testing.T) {
	other := model.NewLogOther()
	other.SetPublic("model_price", float64(0))
	appendBillingStatementIdentitySnapshotWithMode(other, "same-model", "", "")

	adminInfo := other.Snapshot()["admin_info"].(map[string]interface{})
	snapshot := adminInfo["statement_snapshot"].(map[string]interface{})
	assert.Equal(t, "same-model", snapshot["provider_model"])
	assert.Equal(t, "token", snapshot["billing_mode"])
}

func TestAppendPerCallBillingStatementSnapshotDoesNotDependOnFixedPrice(t *testing.T) {
	other := model.NewLogOther()
	other.SetPublic("model_price", float64(-1))
	other.SetPublic("model_ratio", 2.5)
	relayInfo := &relaycommon.RelayInfo{OriginModelName: "task-model"}

	appendPerCallBillingStatementSnapshot(relayInfo, other)

	adminInfo := other.Snapshot()["admin_info"].(map[string]interface{})
	snapshot := adminInfo["statement_snapshot"].(map[string]interface{})
	assert.Equal(t, "task-model", snapshot["provider_model"])
	assert.Equal(t, "per_call", snapshot["billing_mode"])
}

func TestExpressionStatementDoesNotAddConversion(t *testing.T) {
	other := model.NewLogOther()
	other.SetPublic("expr_b64", "cCAqIDI=")
	info := &relaycommon.RelayInfo{OriginModelName: "m", TieredBillingSnapshot: &billingexpr.BillingSnapshot{ExprString: "p * 2", QuotaPerUnit: 123456}}
	appendBillingStatementSnapshot(info, other)
	snapshot := other.Snapshot()["admin_info"].(map[string]any)["statement_snapshot"].(map[string]any)
	assert.NotContains(t, snapshot, "quota_per_unit")
	assert.Equal(t, "cCAqIDI=", snapshot["expr_b64"])
	assert.NotContains(t, other.Snapshot(), "quota_per_unit")
}
