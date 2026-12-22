package model

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/relaykit/dto"
)

// Legacy logs and task structs can both contain default zeros. Only a
// nonzero count or a reported meter proves a value, including zero.
func consumptionCacheCount(n int64, reported *bool) *int64 {
	if reported != nil && !*reported || n == 0 && reported == nil {
		return nil
	}
	return &n
}

func logCache(m *consumptionMeters, other map[string]json.RawMessage, channelTest bool) {
	count := func(key string) *int64 { return consumptionValue[int64](other[key]) }
	if n := count("cache_tokens"); n != nil {
		m.Read = consumptionCacheCount(*n, consumptionValue[bool](other["cache_read_tokens_reported"]))
	}
	// Channel tests always serialize both durations, even when omitted upstream.
	// The aggregate write flag does not establish presence for either duration.
	period := func(key string) *int64 {
		n := count(key)
		if channelTest && n != nil && *n == 0 {
			return nil
		}
		return n
	}
	m.Write5m = period("cache_creation_tokens_5m")
	m.Write1h = period("cache_creation_tokens_1h")
	m.Write12h = count("cache_creation_tokens_12h")
	reported := consumptionValue[bool](other["cache_write_tokens_reported"])
	key := "cache_write_tokens"
	if billingBreakdownString(other["usage_semantic"]) == "anthropic" {
		// OpenRouter can store a cost-derived total without a provider meter.
		if reported == nil {
			return
		}
		key = "cache_creation_tokens"
	}
	if n := count(key); n != nil {
		m.Write = consumptionCacheCount(*n, reported)
	}
}

func taskCache(m *consumptionMeters, u *dto.Usage) {
	d := u.PromptTokensDetails
	m.Read = consumptionCacheCount(int64(d.CachedTokens), u.CacheReadTokensReported)
	if image := d.CachedTokensDetails; image != nil && image.ImageTokens != nil {
		n := int64(*image.ImageTokens)
		m.ImageRead = &n
	}
	// A presence flag applies to the aggregate, not to its TTL breakdown.
	// Only a single populated provider field identifies the reported value.
	switch {
	case d.CachedCreationTokens == 0 && d.CacheCreationInputTokens == 0:
		m.Write = consumptionCacheCount(int64(d.CacheWriteTokens), u.CacheWriteTokensReported)
	case d.CacheWriteTokens == 0 && d.CacheCreationInputTokens == 0:
		m.Write = consumptionCacheCount(int64(d.CachedCreationTokens), u.CacheWriteTokensReported)
	case d.CacheWriteTokens == 0 && d.CachedCreationTokens == 0:
		m.Write = consumptionCacheCount(int64(d.CacheCreationInputTokens), u.CacheWriteTokensReported)
	}
	m.Write5m = consumptionCacheCount(int64(u.ClaudeCacheCreation5mTokens), nil)
	m.Write1h = consumptionCacheCount(int64(u.ClaudeCacheCreation1hTokens), nil)
	if tiers := d.CacheWriteTokensDetails; tiers != nil {
		m.Write30m = consumptionCacheCount(int64(tiers.TTL30mTokens), nil)
		m.Write12h = consumptionCacheCount(int64(tiers.TTL12hTokens), nil)
	}
}
