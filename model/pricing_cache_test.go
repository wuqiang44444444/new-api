package model

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPricingConcurrentInvalidationAndRefresh(t *testing.T) {
	resetPricingEndpointTestTables(t)
	insertPricingEndpointChannel(t, 801, constant.ChannelTypeOpenAI, dto.ChannelOtherSettings{})
	insertPricingEndpointAbility(t, 801, "gemini-vendor-fixture")
	prices, vendors := GetPricing(), GetVendors()
	require.NotEmpty(t, prices)
	require.NotEmpty(t, vendors)
	require.NotEmpty(t, GetSupportedEndpointMap())

	// A pricing request can overlap either plugin invalidation or a manual refresh.
	for i, update := range []func(){InvalidatePricingCache, RefreshPricing} {
		name := []string{"fixture-invalidate", "fixture-refresh"}[i]
		insertPricingEndpointAbility(t, 801, name)
		vendor := Vendor{Name: name}
		require.NoError(t, DB.Create(&vendor).Error)
		start, done := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(done)
			<-start
			update()
		}()
		close(start)
		currentVendors := GetVendors()
		currentPrices := GetPricing()
		endpoints := GetSupportedEndpointMap()
		<-done
		assert.Contains(t, currentVendors, vendors[0])
		assert.Contains(t, pricingByModel(currentPrices), "gemini-vendor-fixture")
		assert.NotEmpty(t, endpoints)
		added := PricingVendor{ID: vendor.Id, Name: name}
		assert.Contains(t, pricingByModel(GetPricing()), name)
		assert.Contains(t, GetVendors(), added)
		assert.NotContains(t, pricingByModel(prices), name)
		assert.NotContains(t, vendors, added)
	}
}
