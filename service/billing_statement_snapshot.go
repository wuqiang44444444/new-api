package service

import (
	"encoding/base64"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

// appendBillingStatementSnapshot persists only identities and classification
// that were true at settlement time. It never evaluates or changes pricing.
// The snapshot lives under admin_info so ordinary user log responses remove it
// together with the other administrator-only fields.
func appendBillingStatementSnapshot(relayInfo *relaycommon.RelayInfo, other *model.LogOther) {
	if relayInfo == nil {
		return
	}
	denomination := 0.0
	if relayInfo.UsesArkAudioBilling() {
		denomination = relayInfo.TieredBillingSnapshot.QuotaPerUnit
	}
	appendBillingStatementIdentitySnapshotWithMode(other, relayInfo.OriginModelName, relayInfo.GetUpstreamModelName(), "", denomination)
}

func appendPerCallBillingStatementSnapshot(relayInfo *relaycommon.RelayInfo, other *model.LogOther) {
	if relayInfo == nil {
		return
	}
	appendBillingStatementIdentitySnapshotWithMode(other, relayInfo.OriginModelName, relayInfo.GetUpstreamModelName(), "per_call")
}

func appendBillingStatementIdentitySnapshot(other *model.LogOther, originModel string, upstreamModel string) {
	appendBillingStatementIdentitySnapshotWithMode(other, originModel, upstreamModel, "")
}

func appendBillingStatementIdentitySnapshotWithMode(other *model.LogOther, originModel string, upstreamModel string, explicitMode string, frozenDenomination ...float64) {
	if other == nil {
		return
	}
	providerModel := strings.TrimSpace(upstreamModel)
	if providerModel == "" {
		providerModel = strings.TrimSpace(originModel)
	}
	if providerModel == "" {
		return
	}
	billingMode := "token"
	if explicitMode == model.BillingReconciliationModePerCall || explicitMode == model.BillingReconciliationModeToken {
		billingMode = explicitMode
	} else if modelPrice, ok := other.Snapshot()["model_price"].(float64); ok && modelPrice > 0 {
		billingMode = "per_call"
	}
	values := other.Snapshot()
	if encoded, ok := values["expr_b64"].(string); ok && encoded != "" {
		billingMode = model.BillingReconciliationModeUnknown
		if expression, err := base64.StdEncoding.DecodeString(encoded); err == nil {
			units, _ := values["usage_units"].(map[string]string)
			billingMode = model.BillingStatementSettledExpressionMode(string(expression), units, values["billing_unit"])
		}
	}
	snapshot := map[string]interface{}{
		"snapshot_version": 1,
		"billing_mode":     billingMode,
		"provider_model":   providerModel,
		"customer_model":   originModel,
	}
	denomination := 0.0
	if len(frozenDenomination) != 0 {
		denomination = frozenDenomination[0]
	}
	if expression, _ := values["expr_b64"].(string); expression == "" && values["task_billing_event"] == nil {
		denomination = common.QuotaPerUnit
	}
	if denomination > 0 && !math.IsInf(denomination, 0) {
		snapshot["quota_per_unit"] = denomination
	}
	for _, key := range []string{
		"model_price", "model_ratio", "completion_ratio", "cache_ratio",
		"group_ratio", "user_group_ratio", "expr_b64", "usage_units",
		"contract_discount", "contract_id", "contract_version", "contract_name", "contract_applicable",
		"billing_unit", "fixed_price", "image_count", "usd_exchange_rate",
	} {
		if value, exists := values[key]; exists {
			snapshot[key] = value
		}
	}
	other.SetAdmin("statement_snapshot", snapshot)
}
