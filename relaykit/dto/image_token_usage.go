package dto

// ImageTokenUsage records reported modality counts for consumption logs.
// A nil count means the upstream did not provide a usable value.
type ImageTokenUsage struct {
	TextInput   *int `json:"text_input,omitempty"`
	ImageInput  *int `json:"image_input,omitempty"`
	TextOutput  *int `json:"text_output,omitempty"`
	ImageOutput *int `json:"image_output,omitempty"`
	// InputDetailsReported also records an upstream input field that was invalid.
	InputDetailsReported bool `json:"-"`
	InvalidTextInput     bool `json:"text_input_invalid,omitempty"`
	InvalidImageInput    bool `json:"image_input_invalid,omitempty"`
	InvalidTextOutput    bool `json:"text_output_invalid,omitempty"`
	InvalidImageOutput   bool `json:"image_output_invalid,omitempty"`
}

// LogEvidence returns the sanitized directional fields, including invalid
// fields whose presence must survive storage and recovery.
func (usage *ImageTokenUsage) LogEvidence() *ImageTokenUsage {
	if usage == nil {
		return nil
	}
	result := *usage
	if result.InputDetailsReported && result.TextInput == nil && result.ImageInput == nil &&
		!result.InvalidTextInput && !result.InvalidImageInput {
		result.InvalidTextInput, result.InvalidImageInput = true, true
	}
	result.InputDetailsReported = false
	return &result
}
