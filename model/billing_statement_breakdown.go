package model

import (
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

type billingStatementBreakdownLog struct {
	RequestId    string
	TokenId      int
	TokenName    string
	ModelName    string
	CreatedAt    int64
	PromptTokens int
	Quota        int
	Other        string
}

type billingStatementCacheWriteTokens struct {
	known       bool
	total       int64
	fiveMinutes int64
	oneHour     int64
	tiers       *BillingCacheWrites
}

func normalizedBillingBreakdownCacheWriteTokens(other map[string]json.RawMessage) billingStatementCacheWriteTokens {
	fiveMinutes, fiveMinutesKnown := billingBreakdownNonNegativeInt(other["cache_creation_tokens_5m"])
	oneHour, oneHourKnown := billingBreakdownNonNegativeInt(other["cache_creation_tokens_1h"])
	twelveHours, twelveHoursKnown := billingBreakdownNonNegativeInt(other["cache_creation_tokens_12h"])
	writeTokens := billingStatementCacheWriteTokens{
		fiveMinutes: fiveMinutes,
		oneHour:     oneHour,
	}
	normalized, normalizedKnown := billingBreakdownNonNegativeInt(other["cache_write_tokens"])
	total, totalKnown := billingBreakdownNonNegativeInt(other["cache_creation_tokens"])
	cachedCreation, cachedCreationKnown := billingBreakdownNonNegativeInt(other["cached_creation_tokens"])
	writeTokens.known = normalizedKnown || totalKnown || cachedCreationKnown || fiveMinutesKnown || oneHourKnown || twelveHoursKnown
	split := fiveMinutes
	addBillingStatementValue(&split, oneHour)
	addBillingStatementValue(&split, twelveHours)
	aggregate := max(normalized, total, cachedCreation)
	writeTokens.total = max(aggregate, split)
	writeTokens.tiers = observedBillingCacheWrites(other, writeTokens.total, aggregate, normalizedKnown || totalKnown || cachedCreationKnown)
	return writeTokens
}

func billingBreakdownInputTokens(
	log billingStatementBreakdownLog,
	other map[string]json.RawMessage,
	cacheReadTokens int64,
	cacheWriteTokens int64,
) (int64, bool) {
	if tokens, ok := billingBreakdownNonNegativeInt(other["input_tokens_total"]); ok && tokens > 0 {
		return tokens, true
	}

	promptTokens := max(int64(log.PromptTokens), int64(0))
	usageSemantic := strings.ToLower(billingBreakdownString(other["usage_semantic"]))
	if usageSemantic == "" {
		usageSemantic = recoverBillingBreakdownInputSemantic(other, cacheReadTokens, promptTokens)
	}
	switch usageSemantic {
	case "anthropic":
		total := promptTokens
		addBillingStatementValue(&total, cacheReadTokens)
		addBillingStatementValue(&total, cacheWriteTokens)
		return total, total > 0
	case "openai", "gemini":
		return promptTokens, promptTokens > 0
	default:
		return 0, false
	}
}

func billingBreakdownNonNegativeInt(raw json.RawMessage) (int64, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, false
	}
	var value int64
	if err := common.Unmarshal(raw, &value); err != nil || value < 0 {
		return 0, false
	}
	return value, true
}

func billingBreakdownString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var value string
	if err := common.Unmarshal(raw, &value); err != nil {
		return ""
	}
	return value
}
