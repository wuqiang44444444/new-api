package controller

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestValidProviderBillingPeriodOnlyAcceptsNaturalMonthStarts(t *testing.T) {
	august := time.Date(2026, time.August, 1, 0, 0, 0, 0, billingSettlementLocation).Unix()
	assert.True(t, validProviderBillingPeriod(august))
	assert.False(t, validProviderBillingPeriod(0))
	assert.False(t, validProviderBillingPeriod(august+1))
}
