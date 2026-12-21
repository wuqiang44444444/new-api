package model

import (
	"encoding/json"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/pkg/modelarkusage"
)

const ModelArkDefaultPageSize = 20

const ModelArkTaskListWindowSeconds int64 = 7 * 24 * 60 * 60

type ModelArkTaskListFilter struct {
	Statuses    []TaskStatus
	TaskIDs     []string
	Model       string
	ServiceTier string
	PageNum     int
	PageSize    int
	Now         int64
}

func ListModelArkVideoTasks(userID, appID int, filter ModelArkTaskListFilter) ([]Task, int64, error) {
	if userID <= 0 || appID <= 0 {
		return []Task{}, 0, nil
	}
	if filter.PageNum <= 0 {
		filter.PageNum = 1
	}
	if filter.PageSize <= 0 {
		filter.PageSize = ModelArkDefaultPageSize
	}
	if filter.Now <= 0 {
		filter.Now = common.GetTimestamp()
	}
	query := DB.Where(
		"user_id = ? AND app_id = ? AND client_protocol = ? AND client_deleted_at = ? AND created_at >= ? AND created_at <= ?",
		userID,
		appID,
		TaskClientProtocolModelArkV3,
		0,
		filter.Now-ModelArkTaskListWindowSeconds,
		filter.Now,
	)
	if len(filter.Statuses) > 0 {
		query = query.Where("status IN ?", filter.Statuses)
	}
	if len(filter.TaskIDs) > 0 {
		query = query.Where("task_id IN ?", filter.TaskIDs)
	}
	var candidates []Task
	if err := query.Order("created_at desc, id desc").Find(&candidates).Error; err != nil {
		return nil, 0, err
	}
	modelName := strings.TrimSpace(filter.Model)
	serviceTier := strings.TrimSpace(filter.ServiceTier)
	filtered := make([]Task, 0, len(candidates))
	for i := range candidates {
		task := candidates[i]
		if modelName != "" && task.Properties.OriginModelName != modelName {
			continue
		}
		taskServiceTier := ""
		if task.PrivateData.ClientRequest != nil {
			taskServiceTier = strings.TrimSpace(task.PrivateData.ClientRequest.ServiceTier)
		}
		if taskServiceTier == "" {
			taskServiceTier = "default"
		}
		if serviceTier != "" && taskServiceTier != serviceTier {
			continue
		}
		filtered = append(filtered, task)
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		if filtered[i].CreatedAt == filtered[j].CreatedAt {
			return filtered[i].ID > filtered[j].ID
		}
		return filtered[i].CreatedAt > filtered[j].CreatedAt
	})
	total := int64(len(filtered))
	if len(filtered) == 0 || filter.PageNum-1 > (len(filtered)-1)/filter.PageSize {
		return []Task{}, total, nil
	}
	start := (filter.PageNum - 1) * filter.PageSize
	end := start + min(filter.PageSize, len(filtered)-start)
	return filtered[start:end], total, nil
}

// ArkTaskID exposes the creation ID for JD ModelArk routes that return a ByteDance task ID.
func (t *Task) ArkTaskID() string {
	if t.PrivateData.VideoUpstreamProtocol == dto.VideoUpstreamProtocolJDCloudModelArkV3 &&
		strings.HasPrefix(t.PrivateData.UpstreamTaskID, "cgt-") {
		return t.PrivateData.UpstreamTaskID
	}
	return ""
}

func (t *Task) ModelArkCreateResponse() dto.ModelArkVideoCreated {
	return dto.ModelArkVideoCreated{ID: t.TaskID, ArkTaskID: t.ArkTaskID()}
}

func (t *Task) ToModelArkVideoTask() *dto.ModelArkVideoTask {
	result := &dto.ModelArkVideoTask{
		ID:          t.TaskID,
		ArkTaskID:   t.ArkTaskID(),
		Model:       t.Properties.OriginModelName,
		Status:      t.Status.ToModelArkVideoStatus(),
		ServiceTier: clientRequestServiceTier(t),
		CreatedAt:   t.CreatedAt,
		UpdatedAt:   t.UpdatedAt,
	}
	var upstream struct {
		OutputFormat          json.RawMessage `json:"output_format"`
		ExecutionExpiresAfter json.RawMessage `json:"execution_expires_after"`
		UpstreamTaskID        json.RawMessage `json:"upstream_task_id"`
		Seed                  json.RawMessage `json:"seed"`
		Tools                 json.RawMessage `json:"tools"`
		Resolution            string          `json:"resolution"`
		Duration              int             `json:"duration"`
		Frames                int             `json:"frames"`
		Ratio                 string          `json:"ratio"`
		FramesPerSecond       int             `json:"framespersecond"`
		GenerateAudio         *bool           `json:"generate_audio"`
		Draft                 *bool           `json:"draft"`
		SafetyIdentifier      string          `json:"safety_identifier"`
		Priority              *int            `json:"priority"`
		ServiceTier           string          `json:"service_tier"`
		Content               struct {
			LastFrameURL string `json:"last_frame_url"`
		} `json:"content"`
		Usage struct {
			CompletionTokens int             `json:"completion_tokens"`
			TotalTokens      int             `json:"total_tokens"`
			PromptTokens     json.RawMessage `json:"prompt_tokens"`
			ToolUsage        json.RawMessage `json:"tool_usage"`
		} `json:"usage"`
	}
	if len(t.Data) > 0 {
		_ = common.Unmarshal(t.Data, &upstream)
	}
	result.Seed = modelArkOptional[int64](upstream.Seed)
	if t.IsJDVideoTask() {
		result.Tools = upstream.Tools
		result.ExecutionExpiresAfter = modelArkOptional[int](upstream.ExecutionExpiresAfter)
		result.OutputFormat = modelArkOptional[string](upstream.OutputFormat)
		result.UpstreamTaskID = modelArkOptional[string](upstream.UpstreamTaskID)
	} else {
		if t.PrivateData.VideoUpstreamProtocol != dto.VideoUpstreamProtocolModelArkV3Compatible && result.Seed != nil && *result.Seed == 0 {
			result.Seed = nil
		}
		result.Usage.ToolUsage = &dto.ModelArkVideoToolUsage{}
	}
	result.Resolution = upstream.Resolution
	result.Duration = upstream.Duration
	result.Frames = upstream.Frames
	result.Ratio = upstream.Ratio
	result.FramesPerSecond = upstream.FramesPerSecond
	result.GenerateAudio = upstream.GenerateAudio
	result.Draft = upstream.Draft
	result.DraftTaskID = t.PrivateData.VideoDraftSourceID
	result.SafetyIdentifier = upstream.SafetyIdentifier
	result.Priority = upstream.Priority
	if result.ServiceTier == "" {
		result.ServiceTier = upstream.ServiceTier
	}
	if result.ServiceTier == "" {
		result.ServiceTier = "default"
	}
	result.Usage.CompletionTokens = upstream.Usage.CompletionTokens
	result.Usage.TotalTokens = upstream.Usage.TotalTokens
	if prompt := modelarkusage.RawCounter(upstream.Usage.PromptTokens); prompt != nil {
		result.Usage.PromptTokens = *prompt
	}
	if search := modelarkusage.RawWebSearch(upstream.Usage.ToolUsage); search != nil {
		result.Usage.ToolUsage = &dto.ModelArkVideoToolUsage{WebSearch: *search}
	}
	t.projectSeedanceAcceptedUsage(result)
	t.projectModelArkDisplayUsage(&result.Usage)
	switch t.Status {
	case TaskStatusSuccess:
		result.Content = &dto.ModelArkVideoTaskContent{VideoURL: "/v1/videos/" + t.TaskID + "/content"}
		if strings.TrimSpace(upstream.Content.LastFrameURL) != "" {
			result.Content.LastFrameURL = "/v1/videos/" + t.TaskID + "/content?part=last_frame"
		}
	case TaskStatusFailure:
		result.Error = t.PublicVideoFailure()
	case TaskStatusProviderContractFailure:
		result.Error = &dto.ModelArkVideoTaskError{Code: "provider_contract_failure", Message: "The provider result violated the published video contract"}
	case TaskStatusCancelled:
		result.Error = &dto.ModelArkVideoTaskError{Code: "cancelled", Message: "Video generation was cancelled"}
	case TaskStatusExpired:
		result.Error = &dto.ModelArkVideoTaskError{Code: "expired", Message: "Video generation expired"}
	}
	return result
}

// Optional response fields are published only when the observation contains
// a value of the advertised JSON type. An explicit zero or empty string survives.
func modelArkOptional[T int | int64 | string](raw json.RawMessage) *T {
	var value *T
	if len(raw) == 0 || common.Unmarshal(raw, &value) != nil {
		return nil
	}
	return value
}

func (s TaskStatus) ToModelArkVideoStatus() string {
	switch s {
	case TaskStatusInProgress, TaskStatusReconciliationRequired:
		return "running"
	case TaskStatusSuccess:
		return "succeeded"
	case TaskStatusFailure, TaskStatusProviderContractFailure:
		return "failed"
	case TaskStatusCancelled:
		return "cancelled"
	case TaskStatusExpired:
		return "expired"
	default:
		return "queued"
	}
}

func ModelArkTaskStatuses(status string) ([]TaskStatus, bool) {
	switch strings.TrimSpace(status) {
	case "":
		return nil, true
	case "queued":
		return []TaskStatus{TaskStatusNotStart, TaskStatusSubmitted, TaskStatusQueued, TaskStatusUnknown}, true
	case "running":
		return []TaskStatus{TaskStatusInProgress, TaskStatusReconciliationRequired}, true
	case "succeeded":
		return []TaskStatus{TaskStatusSuccess}, true
	case "failed":
		return []TaskStatus{TaskStatusFailure, TaskStatusProviderContractFailure}, true
	case "cancelled":
		return []TaskStatus{TaskStatusCancelled}, true
	case "expired":
		return []TaskStatus{TaskStatusExpired}, true
	default:
		return nil, false
	}
}
