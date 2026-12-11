package model

import (
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// The embedded pointer distinguishes legacy rows from a snapshot that explicitly
// froze either count as unknown. The two counts are safe for customer views.
type CustomerInputTokenBreakdown struct {
	InputTextTokens  *int64 `json:"input_text_tokens"`
	InputImageTokens *int64 `json:"input_image_tokens"`
}

func (row CustomerExportRow) HasStatementInputTokenUsage() bool {
	return row.EventType == "consume" && row.BillingMode == BillingReconciliationModeToken &&
		row.RequestCount > 0 && !row.ImageTaskFullyRefunded
}

// StatementInputTokenBreakdown is shared by the statement pages and CSV.
func (row CustomerExportRow) StatementInputTokenBreakdown() CustomerInputTokenBreakdown {
	if !row.HasStatementInputTokenUsage() {
		return CustomerInputTokenBreakdown{}
	}
	if row.CustomerInputTokenBreakdown != nil {
		return *row.CustomerInputTokenBreakdown
	}
	// Older snapshots may only contain the positive image quantity in the
	// price explanation. New snapshots also freeze an unknown result.
	priced := row.frozenImagePricingTokens()
	if priced.InputImageTokens == nil || *priced.InputImageTokens == 0 {
		return CustomerInputTokenBreakdown{}
	}
	return CustomerInputTokenBreakdown{InputImageTokens: priced.InputImageTokens}
}

func (row CustomerExportRow) frozenImagePricingTokens() CustomerInputTokenBreakdown {
	if row.InputTokensUnavailable || row.InputTokens <= 0 || row.CacheReadUnknown ||
		row.CacheReadTokens != 0 || row.CacheWriteTokens != 0 || row.ExplanationStatus != "available" ||
		row.PricingRule != "expression" || row.PriceConversionBasis != "recorded_usd_price" ||
		!strings.Contains(row.BillingLineItems, `"Image In"`) {
		return CustomerInputTokenBreakdown{}
	}

	// The historical expression writer calls p "Text Input" only for native
	// Images requests with a separate image input variable. Require that
	// writer's split-cache line and a reconcilable input partition. These
	// quantities still need corroboration from the original billing meter.
	var lines []struct {
		Label    string `json:"label"`
		Unit     string `json:"unit"`
		Quantity *int64 `json:"quantity"`
	}
	if common.UnmarshalJsonStr(row.BillingLineItems, &lines) != nil {
		return CustomerInputTokenBreakdown{}
	}
	var result CustomerInputTokenBreakdown
	imageCacheRecorded := false
	for _, line := range lines {
		switch line.Label {
		case "Output", "Text Output", "Image Out", "Audio Out":
			continue
		}
		if line.Unit != "token" {
			if line.Label == "Text Input" || line.Label == "Image In" || line.Label == "Image Cache" {
				return CustomerInputTokenBreakdown{}
			}
			continue
		}
		if line.Quantity == nil || *line.Quantity < 0 || *line.Quantity > math.MaxInt32 {
			return CustomerInputTokenBreakdown{}
		}
		switch line.Label {
		case "Text Input":
			if result.InputTextTokens != nil {
				return CustomerInputTokenBreakdown{}
			}
			result.InputTextTokens = line.Quantity
		case "Image In":
			if result.InputImageTokens != nil {
				return CustomerInputTokenBreakdown{}
			}
			result.InputImageTokens = line.Quantity
		case "Image Cache":
			if imageCacheRecorded || *line.Quantity != 0 {
				return CustomerInputTokenBreakdown{}
			}
			imageCacheRecorded = true
		case "Cache Read", "Cache Write", "Cache Write (1h)", "Audio In", "Audio Cache":
			if *line.Quantity != 0 {
				return CustomerInputTokenBreakdown{}
			}
		default:
			return CustomerInputTokenBreakdown{}
		}
	}
	if !imageCacheRecorded || result.InputTextTokens == nil || result.InputImageTokens == nil ||
		*result.InputTextTokens+*result.InputImageTokens != row.InputTokens {
		return CustomerInputTokenBreakdown{}
	}
	return result
}

// FreezeStatementInputTokens records the result while the source log and the
// normalized billing explanation are both available.
func (row *CustomerExportRow) FreezeStatementInputTokens(other map[string]any, recordedInput int64) {
	if row.CustomerInputTokenBreakdown != nil {
		return
	}
	result := CustomerInputTokenBreakdown{}
	row.CustomerInputTokenBreakdown = &result
	if !row.HasStatementInputTokenUsage() {
		return
	}
	admin, _ := other["admin_info"].(map[string]any)
	var inputTotal *int64
	if !row.InputTokensUnavailable {
		inputTotal = &row.InputTokens
	}
	meter := nativeImageBillingMeter(other, admin)
	priced := row.frozenImagePricingTokens()
	image, _ := geminiImageInput(other, admin, inputTotal, recordedInput)
	if image == nil {
		if legacy, estimated := legacyImageInputWithoutBillingMeter(other, admin, inputTotal, recordedInput); !estimated {
			image = legacy
		}
	}
	if image == nil && row.InputTokens == recordedInput {
		measured := historicalImageInput(other, admin, meter, inputTotal)
		if equalImageUsageCount(measured, priced.InputImageTokens) {
			image = measured
		}
	}
	input, reported := directImageUsagePair(other, admin, "input", inputTotal, image)
	result.InputTextTokens, result.InputImageTokens = input.Text, input.Image
	if !reported && input.Image != nil && row.imageBillingMeterProvesText(priced, other, meter) {
		result.InputTextTokens = priced.InputTextTokens
	}
}

func (row CustomerExportRow) imageBillingMeterProvesText(priced CustomerInputTokenBreakdown, other, meter map[string]any) bool {
	for _, key := range []string{"ai", "cr", "img_cr", "cc", "cc1h"} {
		if count := customerStatementDirectInputCount(meter[key]); count == nil || *count != 0 {
			return false
		}
	}
	if cachedAudio, exists := meter["ai_cr"]; exists {
		if count := customerStatementDirectInputCount(cachedAudio); count == nil || *count != 0 {
			return false
		}
	}
	if longCache, exists := meter["cc12h"]; exists {
		if count := customerStatementDirectInputCount(longCache); count == nil || *count != 0 {
			return false
		}
	} else {
		// Earlier logs omit cc12h. Require the old writer's complete
		// meter and an independently reported zero cache-write total.
		if len(meter) != 11 || other["cache_write_tokens_reported"] != true {
			return false
		}
		for _, key := range []string{"ai", "ao", "c", "cc", "cc1h", "cr", "img", "img_cr", "img_o", "len", "p"} {
			if customerStatementDirectInputCount(meter[key]) == nil {
				return false
			}
		}
		if count := customerStatementDirectInputCount(other["cache_write_tokens"]); count == nil || *count != 0 {
			return false
		}
	}
	if value, exists := other["cache_write_tokens_reported"]; exists && value == true {
		if count := customerStatementDirectInputCount(other["cache_write_tokens"]); count == nil || *count != 0 {
			return false
		}
	}
	textCount := customerStatementDirectInputCount(meter["p"])
	cacheCount := customerStatementDirectInputCount(other["cache_tokens"])
	return cacheCount != nil && *cacheCount == 0 && equalImageUsageCount(textCount, priced.InputTextTokens)
}

func customerStatementDirectInputCount(value any) *int64 {
	count, ok := value.(float64)
	if !ok || count < 0 || count > math.MaxInt32 || math.Trunc(count) != count {
		return nil
	}
	result := int64(count)
	return &result
}

// Preserve quantities previously published for the same tracked charge.
// Previously absent quantities may acquire evidence in a new snapshot.
func statementPreservesInputUsage(prior, current CustomerExportRow) bool {
	if !current.HasStatementInputTokenUsage() ||
		!prior.InputTokensUnavailable && (current.InputTokensUnavailable || current.InputTokens != prior.InputTokens) ||
		!prior.CacheReadUnknown && (current.CacheReadUnknown || current.CacheReadTokens != prior.CacheReadTokens) ||
		current.CacheWriteTokens != prior.CacheWriteTokens ||
		current.OutputTokens != prior.OutputTokens {
		return false
	}
	if split := prior.CustomerInputTokenBreakdown; split != nil {
		next := current.StatementInputTokenBreakdown()
		if split.InputTextTokens != nil && !equalImageUsageCount(split.InputTextTokens, next.InputTextTokens) ||
			split.InputImageTokens != nil && !equalImageUsageCount(split.InputImageTokens, next.InputImageTokens) {
			return false
		}
	}
	if prior.CacheWrites == nil {
		return true
	}
	var cache BillingCacheWrites
	if current.CacheWrites != nil {
		cache = *current.CacheWrites
	}
	for _, tier := range [][2]*int64{
		{prior.CacheWrites.Standard, cache.Standard},
		{prior.CacheWrites.FiveMinutes, cache.FiveMinutes},
		{prior.CacheWrites.OneHour, cache.OneHour},
		{prior.CacheWrites.TwelveHours, cache.TwelveHours},
	} {
		if tier[0] != nil && (tier[1] == nil || *tier[0] != *tier[1]) {
			return false
		}
	}
	return true
}

// CustomerFacts decodes the frozen customer projection. Both the API and the
// CSV use the formal statement's persisted normalized input total.
func (line BillingStatementVersionLine) CustomerFacts() (CustomerExportRow, error) {
	var row CustomerExportRow
	if err := common.UnmarshalJsonStr(line.Facts, &row); err != nil {
		return row, err
	}
	row.InputTokens = line.InputTokens
	return row, nil
}
