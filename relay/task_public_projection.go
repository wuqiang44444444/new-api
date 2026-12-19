package relay

import (
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
)

// projectTaskPublicFields is the dashboard and generic customer DTO boundary.
func projectTaskPublicFields(task *model.Task, result *dto.TaskDto) *dto.TaskDto {
	if task.ClientProtocol == "" {
		return result
	}
	if !model.IsLinkVideoTaskClientProtocol(task.ClientProtocol) {
		properties := task.Properties
		properties.UpstreamModelName = ""
		result.Properties = properties
		return result
	}
	result.Properties = struct {
		OriginModelName string `json:"origin_model_name,omitempty"`
	}{OriginModelName: task.Properties.OriginModelName}
	result.Data = nil
	result.ChannelId = 0
	result.ResultURL = ""
	return result
}
