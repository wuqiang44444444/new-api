package model

import "strings"

// The old text settlement writer recorded PromptTokensDetails.ImageTokens
// as image_output, even on image edits. Identify that writer separately from
// the later expression meter and from explicitly reported image output.
// The direction of an estimate is also known, even though its amount cannot
// be published as measured input.
func legacyImageInputWithoutBillingMeter(other, admin map[string]any, total *int64, recorded int64) (*int64, bool) {
	if total == nil || other["image"] != true {
		return nil, false
	}
	if unit, exists := other["billing_unit"]; exists && unit != "token" {
		return nil, false
	}
	if ratio, marked := other["image_ratio"].(float64); !marked || !finiteStatementNumber(ratio) || ratio < 0 {
		return nil, false
	}
	for _, key := range []string{"billing_tokens", "image_token_usage", "image_input"} {
		if _, present := other[key]; present {
			return nil, false
		}
	}
	for _, key := range []string{"image_token_usage", "image_billing_input_tokens"} {
		if _, present := admin[key]; present {
			return nil, false
		}
	}
	path, _ := other["request_path"].(string)
	native := path == "/v1/images/edits" && other["usage_semantic"] == "openai" &&
		other["claude"] != true && admin["usage_billing_path"] == "upstream"
	gemini := (path == "/v1/chat/completions" || (strings.HasPrefix(path, "/v1beta/models/") && IsGeminiImageUsagePath(path))) &&
		other["usage_semantic"] == "gemini"
	estimated := gemini && admin["usage_billing_path"] == "billing-usage-gemini-estimated"
	if !native && !estimated && !(gemini && admin["usage_billing_path"] == "billing-usage-gemini") {
		return nil, false
	}
	if local, exists := admin["local_count_tokens"]; exists && local != false && !(estimated && local == true) {
		return nil, false
	}
	count := customerStatementDirectInputCount(other["image_output"])
	if count == nil || *count == 0 || *count > *total || *count > recorded {
		return nil, false
	}
	return count, estimated
}
