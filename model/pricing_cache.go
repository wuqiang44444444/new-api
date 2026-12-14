package model

import (
	"sync/atomic"
	"time"
)

// The builder allocates fresh slices on every refresh. Readers keep a complete
// generation even if an invalidation races with a pricing or vendor request.
type pricingSnapshot struct {
	prices  []Pricing
	vendors []PricingVendor
	updated time.Time
}

var publishedPricing atomic.Pointer[pricingSnapshot]

func currentPricing() *pricingSnapshot {
	snapshot := publishedPricing.Load()
	if snapshot != nil && len(snapshot.prices) > 0 && time.Since(snapshot.updated) <= time.Minute {
		return snapshot
	}

	updatePricingLock.Lock()
	defer updatePricingLock.Unlock()
	snapshot = publishedPricing.Load()
	if snapshot == nil || len(snapshot.prices) == 0 || time.Since(snapshot.updated) > time.Minute {
		modelSupportEndpointsLock.Lock()
		defer modelSupportEndpointsLock.Unlock()
		updatePricing()
		snapshot = publishedPricing.Load()
	}
	if snapshot == nil {
		// The initial load failed. Keep the cache empty so the next call retries.
		return &pricingSnapshot{}
	}
	return snapshot
}
