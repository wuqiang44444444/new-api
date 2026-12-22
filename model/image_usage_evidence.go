package model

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
