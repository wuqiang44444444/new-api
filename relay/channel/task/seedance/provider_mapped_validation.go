package seedance

import (
	"errors"
	"net/http"

	taskdto "github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// ValidateMappedRequest validates Provider-model capabilities after the shared
// model_mapping authority has selected the exact Provider model, but before
// pricing, hold creation, or Provider I/O.
func (a *TaskAdaptor) ValidateMappedRequest(c *gin.Context, info *relaycommon.RelayInfo) *taskdto.TaskError {
	contract, ok := relaycommon.GetVideoContractRequest(c)
	if !ok || contract.ContractID != taskdto.VideoContractModelArkV3 || contract.ModelArk == nil {
		return service.TaskErrorWrapperLocal(errors.New("Seedance channels require the ModelArk V3 request contract"), "invalid_video_contract", http.StatusBadRequest)
	}

	if taskErr := a.prepareDraft(c, info, contract.ModelArk); taskErr != nil {
		return taskErr
	}

	if SeedanceExtensionProtocolMigrated(a.protocol) {
		if contract.ModelArk.DraftSourceID() != "" {
			if _, err := a.ensureSeedanceCreateConversion(c, info); err != nil {
				code := "invalid_video_parameter"
				var contractErr *relaycommon.VideoContractError
				if errors.As(err, &contractErr) {
					code = contractErr.Code
				}
				return service.TaskErrorWrapperLocal(err, code, http.StatusBadRequest)
			}
			return nil
		}
		if taskErr := service.PrepareVideoReferenceAudio(c, info); taskErr != nil {
			return taskErr
		}
		if a.protocol == dto.VideoUpstreamProtocolSynlinkVideoV1 {
			if err := validateSynlinkMedia(contract.ModelArk, service.GetFunCloudHostedMediaFacts(c)); err != nil {
				return service.TaskErrorWrapperLocal(err, "invalid_video_parameter", http.StatusBadRequest)
			}
		}
		preflight := len(service.GetFunCloudHostedMediaFacts(c)) > 0
		switch a.protocol {
		case dto.VideoUpstreamProtocolViduModelArkV3, dto.VideoUpstreamProtocolMoxingModelArkV1,
			dto.VideoUpstreamProtocolTokenSaveMediaTaskV1, dto.VideoUpstreamProtocolModelArkV3CMCC,
			dto.VideoUpstreamProtocolFunCloudModelArkV3, dto.VideoUpstreamProtocolSynlinkVideoV1:
			preflight = true
		case dto.VideoUpstreamProtocolFeicaiVideosV1:
			// An unsupported operation is a request error under every price mode.
			// Normal Feicai pricing still verifies the plugin's billing multipliers.
			taskType := contract.ModelArk.OmniReferenceTaskType
			preflight = preflight || (taskType != nil && *taskType != "auto")
		}
		if preflight {
			if _, err := a.ensureSeedanceCreateConversion(c, info); err != nil {
				return service.TaskErrorWrapperLocal(err, "invalid_video_parameter", http.StatusBadRequest)
			}
		}
		return nil
	}
	return service.TaskErrorWrapperLocal(errors.New("video protocol is not registered for new requests"), "invalid_video_parameter", http.StatusBadRequest)
}
