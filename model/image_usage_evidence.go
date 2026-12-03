package model

import (
	"bytes"

	"github.com/QuantumNous/new-api/common"
)

// Native Images is the writer whose stored expression quantities can be
// compared to the reported image modalities.
func nativeImageRequest(path string) bool {
	return path == "/v1/images/edits" || path == "/v1/images/generations"
}

func nativeImageBillingMeter(other, admin map[string]any) map[string]any {
	path, _ := other["request_path"].(string)
	if !nativeImageRequest(path) || other["usage_semantic"] != "openai" ||
		other["claude"] == true || other["billing_unit"] != "token" ||
		admin["usage_billing_path"] != "upstream" || admin["local_count_tokens"] == true {
		return nil
	}
	meter, _ := other["billing_tokens"].(map[string]any)
	return meter
}

// ImageBillingInputEvidence reads the native pricing quantity, including logs
// written before the pricing quantity had an unambiguous name.
func ImageBillingInputEvidence(other, admin map[string]any) any {
	if input, exists := admin["image_billing_input_tokens"]; exists {
		return input
	}
	return other["image_output"]
}

type imageModalityUsage struct {
	Text  *int64
	Image *int64
}

func historicalImageInput(other, admin, meter map[string]any, inputTotal *int64) *int64 {
	if other["image"] != true || inputTotal == nil {
		return nil
	}
	image := customerStatementDirectInputCount(meter["img"])
	cacheImage := customerStatementDirectInputCount(meter["img_cr"])
	length := customerStatementDirectInputCount(meter["len"])
	priced := customerStatementDirectInputCount(ImageBillingInputEvidence(other, admin))
	if image == nil || *image == 0 || *image > *inputTotal || cacheImage == nil || *cacheImage != 0 ||
		!equalImageUsageCount(length, inputTotal) || !equalImageUsageCount(image, priced) {
		return nil
	}
	return image
}

func imageUsageEvidence(other map[string]any, inputTotal, outputTotal, geminiImage *int64) (input, output imageModalityUsage) {
	admin, _ := other["admin_info"].(map[string]any)
	meter := nativeImageBillingMeter(other, admin)
	imageIn := historicalImageInput(other, admin, meter, inputTotal)
	if geminiImage != nil {
		imageIn = geminiImage
	}
	imageOut := customerStatementDirectInputCount(meter["img_o"])
	if imageOut == nil || *imageOut == 0 || outputTotal == nil || *imageOut > *outputTotal {
		imageOut = nil
	}
	input, _ = directImageUsagePair(other, admin, "input", inputTotal, imageIn)
	output, _ = directImageUsagePair(other, admin, "output", outputTotal, imageOut)
	return input, output
}

// Both sides use the same validation. A reported field which did not survive
// validation blocks substitution of the corresponding pricing quantity.
func directImageUsagePair(other, admin map[string]any, side string, total, pricedImage *int64) (imageModalityUsage, bool) {
	textKey, imageKey := "text_"+side, "image_"+side
	var result imageModalityUsage
	var textPresent, imagePresent bool
	for i, source := range []map[string]any{admin, other} {
		raw, exists := source["image_token_usage"]
		if !exists {
			continue
		}
		pair, valid := raw.(map[string]any)
		if !valid || (i == 0 && side == "input" && len(pair) == 0) {
			return imageModalityUsage{}, true
		}
		text, hasText := pair[textKey]
		image, hasImage := pair[imageKey]
		if pair[textKey+"_invalid"] == true {
			text, hasText = nil, true
		}
		if pair[imageKey+"_invalid"] == true {
			image, hasImage = nil, true
		}
		textCount := customerStatementDirectInputCount(text)
		imageCount := customerStatementDirectInputCount(image)
		if total != nil {
			if textCount != nil && *textCount > *total {
				textCount = nil
			}
			if imageCount != nil && *imageCount > *total {
				imageCount = nil
			}
			if textCount != nil && imageCount != nil && *textCount+*imageCount > *total {
				textCount, imageCount = nil, nil
			}
		}
		if hasText {
			if !textPresent {
				result.Text = textCount
			} else if !equalImageUsageCount(result.Text, textCount) {
				result.Text = nil
			}
			textPresent = true
		}
		if hasImage {
			if !imagePresent {
				result.Image = imageCount
			} else if !equalImageUsageCount(result.Image, imageCount) {
				result.Image = nil
			}
			imagePresent = true
		}
	}
	if !imagePresent {
		result.Image = pricedImage
	} else if result.Image != nil && pricedImage != nil && *result.Image != *pricedImage {
		result.Image = nil
	}
	if total != nil && result.Text != nil && result.Image != nil &&
		*result.Text+*result.Image > *total {
		return imageModalityUsage{}, true
	}
	return result, textPresent || imagePresent
}

func equalImageUsageCount(left, right *int64) bool {
	return left != nil && right != nil && *left == *right
}

// Scope all observations to the same completed task. Retries may supply
// additional evidence, but conflicting quantities cannot become a subtotal.
func (pieces *usageTaskPieces) observeImageTokens(key string, count *int64) {
	if pieces.imageTokenConflicts[key] {
		return
	}
	previous, known := pieces.tokenDetails[key]
	if count == nil || known && previous != *count {
		if pieces.imageTokenConflicts == nil {
			pieces.imageTokenConflicts = make(map[string]bool)
		}
		pieces.imageTokenConflicts[key] = true
		delete(pieces.tokenDetails, key)
		return
	}
	if !known {
		mergeUsageTokenDetails(&pieces.tokenDetails, map[string]int64{key: *count})
	}
}

func (pieces *usageTaskPieces) applyStoredImageUsage(image *TaskImageExecutionData) error {
	evidence := image.InputTokenUsage
	if evidence == nil {
		// Older tasks stored positive provider quantities, without the
		// field presence needed to distinguish a reported zero.
		if details := image.Usage.InputTokensDetails; details != nil && details.ImageTokens > 0 && int64(details.ImageTokens) <= pieces.input {
			count := int64(details.ImageTokens)
			pieces.observeImageTokens("image_input", &count)
		}
		if details := image.Usage.OutputTokensDetails; details != nil && details.ImageTokens > 0 && int64(details.ImageTokens) <= pieces.output {
			count := int64(details.ImageTokens)
			pieces.observeImageTokens("image_output", &count)
		}
		return nil
	}
	raw, err := common.Marshal(evidence)
	if err != nil {
		return err
	}
	var details map[string]any
	if err := common.Unmarshal(raw, &details); err != nil {
		return err
	}
	other := map[string]any{"admin_info": map[string]any{"image_token_usage": details}}
	input, output := imageUsageEvidence(other, &pieces.input, &pieces.output, nil)
	if evidence.ImageInput != nil || evidence.InvalidImageInput || len(details) == 0 {
		pieces.observeImageTokens("image_input", input.Image)
	}
	if evidence.ImageOutput != nil || evidence.InvalidImageOutput {
		pieces.observeImageTokens("image_output", output.Image)
	}
	return nil
}

// Pricing may replace the total token operands. Reported image tokens
// remain a separate telemetry measure even for a non-token priced call.
func (metrics *UsageAnalyticsMetrics) retainObservedImageTokens() {
	delete(metrics.TokenDetails, "audio_input")
	delete(metrics.TokenDetails, "audio_output")
	if len(metrics.TokenDetails) == 0 {
		metrics.TokenDetails = nil
	}
}

func (metrics *UsageAnalyticsMetrics) noteMissingImageTokens() {
	if _, exists := metrics.TokenDetails["image_input"]; !exists {
		metrics.ImageInputMissingRows++
	}
	if _, exists := metrics.TokenDetails["image_output"]; !exists {
		metrics.ImageOutputMissingRows++
	}
}

func usageImageTokenDetails(row usageLogRow) (map[string]int64, int64) {
	if row.fact.Type != LogTypeConsume {
		return nil, 0
	}
	path := billingBreakdownString(row.other["request_path"])
	adminHasDirect := bytes.Contains(row.other["admin_info"], []byte(`"image_token_usage"`))
	geminiImageEvidence := IsGeminiImageUsagePath(path) && (len(row.other["image_output"]) != 0 ||
		bytes.Contains(row.other["admin_info"], []byte(`"image_billing_input_tokens"`)))
	nativeImageEvidence := nativeImageRequest(path) && len(row.other["billing_tokens"]) != 0 ||
		path == "/v1/images/edits" && len(row.other["image_output"]) != 0
	if !adminHasDirect && len(row.other["image_token_usage"]) == 0 &&
		len(row.other["image_input"]) == 0 && !geminiImageEvidence && !nativeImageEvidence {
		return nil, 0
	}
	var other map[string]any
	if common.UnmarshalJsonStr(row.fact.Other, &other) != nil {
		return nil, 0
	}
	var inputTotal *int64
	if !row.parsed.inputTokensUnavailable {
		inputTotal = &row.parsed.inputTokens
	}
	admin, _ := other["admin_info"].(map[string]any)
	imageInput, legacyInput := geminiImageInput(other, admin, inputTotal, row.parsed.recordedInputTokens)
	var mislabelled int64
	if legacyInput {
		mislabelled = *imageInput
	}
	if imageInput == nil {
		if legacy, estimated := legacyImageInputWithoutBillingMeter(other, admin, inputTotal, row.parsed.recordedInputTokens); legacy != nil {
			mislabelled = *legacy
			if !estimated {
				imageInput = legacy
			}
		}
	}
	input, output := imageUsageEvidence(other, inputTotal, &row.parsed.outputTokens, imageInput)
	details := make(map[string]int64, 2)
	if input.Image != nil {
		details["image_input"] = *input.Image
	} else if count, known := billingBreakdownNonNegativeInt(row.other["image_input"]); known &&
		count <= row.parsed.inputTokens && !row.parsed.inputTokensUnavailable && !adminHasDirect &&
		len(row.other["image_token_usage"]) == 0 && len(row.other["billing_tokens"]) == 0 {
		details["image_input"] = count
	}
	if output.Image != nil {
		details["image_output"] = *output.Image
	}
	// The prior usage writer summed this top-level value as output.
	// Only subtract amounts whose legacy input origin is corroborated.
	if mislabelled == 0 && len(row.other["image_output"]) != 0 && admin["image_billing_input_tokens"] == nil {
		meter := nativeImageBillingMeter(other, admin)
		if count := historicalImageInput(other, admin, meter, inputTotal); count != nil {
			mislabelled = *count
		}
	}
	return details, mislabelled
}
