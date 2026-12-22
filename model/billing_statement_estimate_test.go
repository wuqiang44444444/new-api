package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// name/count/price alone do not freeze historical quota conversion or rounding.
func TestHistoricalToolSurchargeDoesNotInventConversion(t *testing.T) {
	row := CustomerBillingLogRow(&Log{Type: LogTypeConsume, Quota: 123, Other: `{"group_ratio":0.5,"contract_applicable":false,"tool_surcharges":[{"name":"web_search","count":2,"price":10}]}`})
	assert.EqualValues(t, 123, row.Quota)
	assert.Empty(t, row.RecordedOriginal)
	assert.Contains(t, row.EstimateReasons, BillingEstimateAuxiliaryCharge)
}
