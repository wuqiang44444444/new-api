package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCustomerUsageFixedTierMeterUsesSettledBranch(t *testing.T) {
	const expression = `param("quality") == "fixed" ? tier("image", fixed(0.04)) * image_count : tier("flat", fixed(0.1))`
	assert.Equal(t, customerUsagePerImage, CustomerUsageFixedTierMeter(expression, "image"))
	assert.Equal(t, BillingReconciliationModePerCall, CustomerUsageFixedTierMeter(expression, "flat"))
	assert.Equal(t, BillingReconciliationModeUnknown, CustomerUsageFixedTierMeter(expression, "missing"))
	const ambiguous = `param("quality") == "fixed" ? tier("same", fixed(0.04)) * image_count : tier("same", fixed(0.1))`
	assert.Equal(t, BillingReconciliationModeUnknown, CustomerUsageFixedTierMeter(ambiguous, "same"))
}
