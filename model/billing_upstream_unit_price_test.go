package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUpstreamFixedUnitPriceRequiresAgreementWithOriginalAmount(t *testing.T) {
	for _, test := range []struct {
		name, other string
		want        bool
	}{
		{"consistent", `{"model_price":1,"group_ratio":1,"contract_applicable":false,"admin_info":{"statement_original_quota":500000}}`, true},
		{"conflicting", `{"model_price":2,"group_ratio":1,"contract_applicable":false,"admin_info":{"statement_original_quota":500000}}`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			log := Log{Type: LogTypeConsume, ModelName: "fixed-fixture", Quota: 500000, Other: test.other}
			fact := upstreamBillingLogFact(log, "")
			item := projectUpstreamBillingDetail(log, fact, parseBillingReconciliationLog(fact), false)
			require.NotNil(t, item.OriginalAmount)
			assert.EqualValues(t, 500000, *item.OriginalAmount)
			if test.want {
				assert.Equal(t, []BillingUnitPrice{{"Model Price", "request", 1, 1}}, item.UnitPrices)
			} else {
				assert.Empty(t, item.UnitPrices)
			}
		})
	}
}
