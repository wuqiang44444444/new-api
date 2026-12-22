package service

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCustomerStatementLogKeepsOutputAndInputEvidenceSeparate(t *testing.T) {
	for _, tt := range []struct {
		name          string
		inputReported bool
		public        bool
	}{
		{name: "output-only legacy log", public: true},
		{name: "output-only expression log"},
		{name: "invalid input with valid output in legacy log", inputReported: true, public: true},
		{name: "invalid input with valid output in expression log", inputReported: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			other := model.NewLogOther()
			appendImageTokenUsageForLog(other, &dto.Usage{ImageTokenUsage: &dto.ImageTokenUsage{
				ImageOutput: common.GetPointer(20), InputDetailsReported: tt.inputReported,
			}}, tt.public)
			var logged struct {
				Public *dto.ImageTokenUsage `json:"image_token_usage"`
				Admin  struct {
					Input *dto.ImageTokenUsage `json:"image_token_usage"`
				} `json:"admin_info"`
			}
			raw, err := common.Marshal(other)
			require.NoError(t, err)
			require.NoError(t, common.Unmarshal(raw, &logged))
			if tt.public {
				require.NotNil(t, logged.Public)
				assert.Equal(t, common.GetPointer(20), logged.Public.ImageOutput)
			} else {
				assert.Nil(t, logged.Public)
			}
			require.NotNil(t, logged.Admin.Input)
			assert.Equal(t, common.GetPointer(20), logged.Admin.Input.ImageOutput)
			assert.Equal(t, tt.inputReported, logged.Admin.Input.InvalidTextInput)
			assert.Equal(t, tt.inputReported, logged.Admin.Input.InvalidImageInput)
		})
	}
}
