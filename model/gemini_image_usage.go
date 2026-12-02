package model

import "strings"

// IsGeminiImageUsagePath identifies the synchronous entries sharing the
// Gemini prompt modality evidence.
func IsGeminiImageUsagePath(path string) bool {
	if path == "/v1/chat/completions" || path == "/v1/responses" {
		return true
	}
	resource, ok := strings.CutPrefix(path, "/v1beta/models/")
	if !ok {
		return false
	}
	model, action, _ := strings.Cut(resource, ":")
	return model != "" && !strings.Contains(model, "/") &&
		(action == "generateContent" || action == "streamGenerateContent")
}

// Gemini settlement logs the canonical prompt IMAGE count. Older logs wrote the
// same count to the top-level image_output key together with the image ratio.
func geminiImageInput(other, admin map[string]any, inputTotal *int64, recordedInput int64) (count *int64, legacy bool) {
	path, _ := other["request_path"].(string)
	if inputTotal == nil || !IsGeminiImageUsagePath(path) || other["usage_semantic"] != "gemini" || other["billing_unit"] != "token" ||
		admin["usage_billing_path"] != "billing-usage-gemini" || other["image"] != true {
		return nil, false
	}
	raw, current := admin["image_billing_input_tokens"]
	if !current {
		_, marked := other["image_ratio"]
		_, meter := other["billing_tokens"]
		_, direct := other["image_token_usage"]
		_, adminDirect := admin["image_token_usage"]
		_, directImage := other["image_input"]
		if !marked || meter || direct || adminDirect || directImage {
			return nil, false
		}
		raw = other["image_output"]
	}
	count = customerStatementDirectInputCount(raw)
	if count == nil || *count == 0 || *count > *inputTotal || *count > recordedInput {
		return nil, false
	}
	return count, !current
}
