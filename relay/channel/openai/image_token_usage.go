package openai

import (
	"math"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/tidwall/gjson"
)

func recordImageTokenUsage(usage *dto.Usage, body []byte) {
	inputPath := "usage.prompt_tokens_details"
	if usage.InputTokensDetails != nil {
		inputPath = "usage.input_tokens_details"
	}
	outputPath := "usage.completion_tokens_details"
	if usage.OutputTokensDetails != nil {
		outputPath = "usage.output_tokens_details"
	}
	inputDetails := gjson.GetBytes(body, inputPath)
	textInput, imageInput := reportedImageTokenDetails(inputDetails, usage.PromptTokens)
	outputDetails := gjson.GetBytes(body, outputPath)
	textOutput, imageOutput := reportedImageTokenDetails(outputDetails, usage.CompletionTokens)
	// Preserve the presence of invalid input evidence so a customer statement
	// cannot substitute historical pricing quantities for a conflicting report.
	inputReported := inputDetails.Get("text_tokens").Exists() || inputDetails.Get("image_tokens").Exists()
	if inputReported || outputDetails.Get("text_tokens").Exists() || outputDetails.Get("image_tokens").Exists() {
		usage.ImageTokenUsage = &dto.ImageTokenUsage{
			TextInput: textInput, ImageInput: imageInput,
			TextOutput: textOutput, ImageOutput: imageOutput,
			InputDetailsReported: inputReported,
			InvalidTextInput:     textInput == nil && inputDetails.Get("text_tokens").Exists(),
			InvalidImageInput:    imageInput == nil && inputDetails.Get("image_tokens").Exists(),
			InvalidTextOutput:    textOutput == nil && outputDetails.Get("text_tokens").Exists(),
			InvalidImageOutput:   imageOutput == nil && outputDetails.Get("image_tokens").Exists(),
		}
	}
}

func reportedImageTokenDetails(details gjson.Result, total int) (text, image *int) {
	text = reportedImageTokenCount(details.Get("text_tokens"), total)
	image = reportedImageTokenCount(details.Get("image_tokens"), total)
	if text != nil && image != nil && *text > total-*image {
		return nil, nil
	}
	return text, image
}

func reportedImageTokenCount(value gjson.Result, total int) *int {
	if value.Type != gjson.Number || value.Num < 0 || value.Num > math.MaxInt32 ||
		math.Trunc(value.Num) != value.Num || value.Num > float64(total) {
		return nil
	}
	count := int(value.Num)
	return &count
}
