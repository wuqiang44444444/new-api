package model

import (
	"encoding/base64"
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
)

// Cache evidence is independent of settlement. Never infer availability from
// model names or current channel settings. Recorded billing zeroes are usable
// even when the provider response omitted the optional meter.
type upstreamCacheEvidence uint8

const (
	upstreamCacheRecorded upstreamCacheEvidence = iota
	upstreamCacheLegacyUnknown
	upstreamCacheNotReported
)

func upstreamCacheMeterEvidence(other map[string]json.RawMessage, marker string, known bool) upstreamCacheEvidence {
	if known {
		return upstreamCacheRecorded
	}
	if raw, exists := other[marker]; exists {
		reported, valid := billingReconciliationBool(raw)
		if valid && !reported {
			return upstreamCacheNotReported
		}
		return upstreamCacheLegacyUnknown
	}
	return upstreamCacheLegacyUnknown
}

// Seconds are read only from a recorded meter with a frozen second unit.
// Creation holds are estimates, and ordinary customer refunds are not usage.
// Missing or ambiguous meter evidence remains unknown; no price back-solving.
func upstreamBillingSeconds(log billingReconciliationLog, parsed parsedBillingReconciliationLog) (*decimal.Decimal, bool, bool) {
	if parsed.frozenBillableSeconds != nil || parsed.frozenSecondsMissing != nil {
		return parsed.frozenBillableSeconds, parsed.frozenSecondsMissing != nil && *parsed.frozenSecondsMissing, true
	}
	if parsed.billingMode != BillingReconciliationModePerSecond || (log.Type == LogTypeRefund && !isProviderTaskUsageAdjustment(log)) {
		return nil, false, false
	}
	var other map[string]json.RawMessage
	if common.UnmarshalJsonStr(log.Other, &other) != nil {
		return nil, true, false
	}
	if billingBreakdownString(other["task_billing_event"]) == "create" {
		return nil, false, false
	}
	snapshotRaw := other["statement_snapshot"]
	if len(snapshotRaw) == 0 {
		var admin map[string]json.RawMessage
		_ = common.Unmarshal(other["admin_info"], &admin)
		snapshotRaw = admin["statement_snapshot"]
	}
	var snapshot map[string]json.RawMessage
	_ = common.Unmarshal(snapshotRaw, &snapshot)
	var units map[string]string
	unitRaw := billingReconciliationSnapshotRaw(snapshot, other, "usage_units")
	if len(unitRaw) == 0 {
		expression, err := base64.StdEncoding.DecodeString(billingBreakdownString(billingReconciliationSnapshotRaw(snapshot, other, "expr_b64")))
		if err == nil && BillingStatementExpressionMode(string(expression), nil) == BillingReconciliationModePerSecond {
			// The reserved historical duration probe already defines seconds. Its
			// missing value must not be misreported as a missing unit.
			return nil, true, true
		}
	}
	if common.Unmarshal(unitRaw, &units) != nil {
		return nil, true, false
	}
	var facts map[string]json.RawMessage
	factsKnown := common.Unmarshal(other["usage_facts"], &facts) == nil
	meters := frozenSecondMeters(customerExportFacts{other: other, snapshot: snapshot}, units)
	if len(meters) != 1 {
		return nil, true, false
	}
	// The frozen unit names the meter even when the measured value itself was
	// never recorded or is unreadable: callers keep the two gaps separate.
	if !factsKnown {
		return nil, true, true
	}
	value, ok := billingReconciliationFloat(facts[meters[0]])
	if !ok || value < 0 {
		return nil, true, true
	}
	seconds := decimal.NewFromFloat(value)
	return &seconds, false, true
}
