package service

import (
	"math"
	"strings"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

func appendImageUsageForLog(other *model.LogOther, usage *dto.Usage) {
	if usage != nil && usage.CacheReadTokensReported != nil {
		other.SetPublic("cache_read_tokens_reported", *usage.CacheReadTokensReported)
	}
	if usage != nil && usage.CacheWriteTokensReported != nil {
		other.SetPublic("cache_write_tokens_reported", *usage.CacheWriteTokensReported)
		if *usage.CacheWriteTokensReported {
			other.SetPublic("cache_write_tokens", usage.PromptTokensDetails.CacheCreationTokensTotal())
		}
	}
	if usage != nil && usage.InputImages != nil {
		other.SetPublic("input_images", *usage.InputImages)
	}
}

// Retain the existing public fields and persist evidence for both directions.
func appendImageTokenUsageForLog(other *model.LogOther, usage *dto.Usage, public bool) {
	if usage == nil || usage.ImageTokenUsage == nil {
		return
	}
	split := usage.ImageTokenUsage
	if public && (split.TextInput != nil || split.ImageInput != nil || split.TextOutput != nil || split.ImageOutput != nil) {
		other.SetPublic("image_token_usage", dto.ImageTokenUsage{
			TextInput: split.TextInput, ImageInput: split.ImageInput,
			TextOutput: split.TextOutput, ImageOutput: split.ImageOutput,
		})
	}
	appendImageTokenEvidence(other, split)
}

func appendImageTokenEvidence(other *model.LogOther, usage *dto.ImageTokenUsage) {
	if evidence := usage.LogEvidence(); evidence != nil {
		other.SetAdmin("image_token_usage", evidence)
	}
}

func appendGeminiTextInputEvidence(other *model.LogOther, usage *dto.Usage, path string) {
	if usage == nil || usage.ImageTokenUsage != nil || usage.BillingUsage == nil ||
		usage.BillingUsage.Estimated || usage.BillingUsage.Source != dto.BillingUsageSourceGeminiChat ||
		!model.IsGeminiImageUsagePath(path) {
		return
	}
	metadata := usage.BillingUsage.GeminiUsageMetadata
	if metadata == nil {
		return
	}
	var text int64
	for _, group := range []struct {
		total   int
		details []dto.GeminiPromptTokensDetails
	}{
		{metadata.PromptTokenCount, metadata.PromptTokensDetails},
		{metadata.ToolUsePromptTokenCount, metadata.ToolUsePromptTokensDetails},
	} {
		var reported int64
		for _, detail := range group.details {
			if detail.TokenCount < 0 || detail.TokenCount > math.MaxInt32 {
				return
			}
			reported += int64(detail.TokenCount)
			if strings.EqualFold(strings.TrimSpace(detail.Modality), "TEXT") {
				text += int64(detail.TokenCount)
			}
		}
		// A reported text count from only one input group is not a total.
		if reported != int64(group.total) {
			return
		}
	}
	if text > 0 && text <= math.MaxInt32 {
		count := int(text)
		appendImageTokenEvidence(other, &dto.ImageTokenUsage{TextInput: &count})
	}
}
