package model

import (
	"encoding/base64"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExportDurationsUseTheFrozenTierAndExcludeSelectionMeters(t *testing.T) {
	expression := `u("gate_seconds") > 3 ? tier("long", u("long_seconds") * 2 + u("count")) : tier("short", u("short_seconds") + u("count"))`
	other, err := common.Marshal(map[string]any{
		"matched_tier": "long", "expr_b64": base64.StdEncoding.EncodeToString([]byte(expression)),
		"usage_units": map[string]string{"gate_seconds": "second", "long_seconds": "second", "short_seconds": "second", "count": "count"},
		"usage_facts": map[string]any{"gate_seconds": 4, "long_seconds": 8, "short_seconds": 2, "count": 1},
	})
	require.NoError(t, err)
	fact := billingReconciliationLog{Type: LogTypeConsume, Other: string(other)}
	values := exportBillingDurations(fact, parsedBillingReconciliationLog{billingMode: BillingReconciliationModeDurationAndCount},
		loadCustomerExportFacts(fact.Other))
	require.Len(t, values, 1)
	assert.Equal(t, "8", values["long_seconds"].String())
}
