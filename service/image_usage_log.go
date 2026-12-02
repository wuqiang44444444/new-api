package service

import (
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
