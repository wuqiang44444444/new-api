package controller

import (
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/clienterrlog"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const (
	officialVideoWindowSeconds     = 24 * 60 * 60
	videoResultDeliveryTimeKey     = "link.videoResultDeliveryTime"
	videoResultDeliveryReady       = "ready"
	videoResultDeliveryPreparing   = "preparing"
	videoResultDeliveryUnavailable = "unavailable"
)

// videoResultDeliveryParts 汇总一个任务的主视频与尾帧交付状态。
type videoResultDeliveryParts struct {
	status   string
	videoURL string
	frameURL string
}

// resolveVideoResultDelivery 汇总范围内任务的交付状态与签名地址。存储禁用
// 或对象缺失按合同失败关闭；签名 URL 只在本次响应内使用，不落日志。
func resolveVideoResultDelivery(c *gin.Context, task *model.Task) videoResultDeliveryParts {
	parts := videoResultDeliveryParts{status: videoResultDeliveryPreparing}
	if !service.VideoResultTransferScoped(task) {
		parts.status = ""
		return parts
	}
	rows, err := model.ListVideoResultObjects(task.TaskID)
	if err != nil {
		parts.status = videoResultDeliveryPreparing
		return parts
	}
	// A main part without a registration can only be recovered inside the sweep window.
	if task.FinishTime < service.VideoResultSweepWindowStart() {
		parts.status = videoResultDeliveryUnavailable
	}
	var frame *model.TaskVideoResultObject
	now := videoResultDeliveryTime(c)
	for i := range rows {
		row := &rows[i]
		if row.UserID != task.UserId || row.AppID != task.AppID {
			continue
		}
		switch row.Part {
		case model.TaskVideoResultPartVideo:
			parts.videoURL, parts.status, _ = registeredVideoResult(c, task, row, http.MethodGet, now)
		case model.TaskVideoResultPartLastFrame:
			frame = row
		}
	}
	// Hosted-only tasks have always exposed the frame after the main video is ready.
	if frame != nil && (parts.status == videoResultDeliveryReady ||
		task.OfficialVideoResult(model.TaskVideoResultPartVideo) != "" || task.OfficialVideoResult(frame.Part) != "") {
		parts.frameURL, _, _ = registeredVideoResult(c, task, frame, http.MethodGet, now)
	}
	return parts
}

// A list and all of its parts share one instant, even at the 24-hour boundary.
func videoResultDeliveryTime(c *gin.Context) int64 {
	if now := c.GetInt64(videoResultDeliveryTimeKey); now != 0 {
		return now
	}
	now := time.Now().Unix()
	c.Set(videoResultDeliveryTimeKey, now)
	return now
}

// 登记状态只描述 OSS 副本，不能用它判断本次 HEAD 是否应读取官方元数据。
func registeredVideoResult(c *gin.Context, task *model.Task, row *model.TaskVideoResultObject, method string, now int64) (raw, status string, direct bool) {
	if finished := task.FinishTime; finished > 0 && finished <= now && now-finished < officialVideoWindowSeconds {
		if original := task.OfficialVideoResult(row.Part); original != "" {
			return original, videoResultDeliveryReady, true
		}
	}
	switch row.Status {
	case model.TaskVideoResultStatusPending, model.TaskVideoResultStatusTransferring:
		return "", videoResultDeliveryPreparing, false
	case model.TaskVideoResultStatusReady:
		signed, _, err := service.PresignVideoResultDownload(c.Request.Context(), row, method)
		if err != nil {
			return "", videoResultDeliveryPreparing, false
		}
		return signed, videoResultDeliveryReady, false
	default:
		// 没有副本且不在转存队列中的部件不会自行就绪。
		return "", videoResultDeliveryUnavailable, false
	}
}

func applyVideoResultDelivery(c *gin.Context, task *model.Task, projected *dto.ModelArkVideoTask) {
	if projected == nil || projected.Content == nil {
		return
	}
	parts := resolveVideoResultDelivery(c, task)
	if parts.status == "" {
		return
	}
	projected.Content.DeliveryStatus = parts.status
	projected.Content.VideoURL = parts.videoURL
	projected.Content.LastFrameURL = parts.frameURL
}

// serveVideoResultDelivery uses the same part selection as authorized task queries.
// 返回 true 表示已接管响应。
func serveVideoResultDelivery(c *gin.Context, task *model.Task) bool {
	if !service.VideoResultTransferScoped(task) {
		return false
	}
	contentPart := strings.TrimSpace(c.Query("part"))
	if contentPart != "" && contentPart != model.TaskVideoResultPartLastFrame {
		modelArkVideoError(c, http.StatusBadRequest, "invalid_content_part", "Content part is not supported")
		return true
	}
	rows, err := model.ListVideoResultObjects(task.TaskID)
	if err != nil {
		attachVideoDeliveryError(c, "video_delivery_lookup_failed", "internal_error")
		modelArkVideoError(c, http.StatusInternalServerError, "internal_error", "Failed to query video delivery")
		return true
	}
	part := model.TaskVideoResultPartVideo
	if contentPart == model.TaskVideoResultPartLastFrame {
		part = model.TaskVideoResultPartLastFrame
	}
	partPresent := false
	for i := range rows {
		row := &rows[i]
		if row.Part != part || row.UserID != task.UserId || row.AppID != task.AppID {
			continue
		}
		partPresent = true
		raw, status, direct := registeredVideoResult(c, task, row, c.Request.Method, videoResultDeliveryTime(c))
		switch status {
		case videoResultDeliveryReady:
			if direct && c.Request.Method == http.MethodHead {
				serveOfficialVideoResultHead(c, raw)
			} else {
				c.Header("Location", raw)
				c.Status(http.StatusFound)
				c.Writer.WriteHeaderNow()
			}
			return true
		case videoResultDeliveryUnavailable:
			reason := "video_delivery_unavailable"
			if row.Status != model.TaskVideoResultStatusUnavailable {
				reason = "video_delivery_invalid_object_state"
			}
			attachVideoDeliveryError(c, reason, "video_delivery_unavailable")
			modelArkVideoError(c, http.StatusGone, "video_delivery_unavailable", "Video delivery is unavailable")
			return true
		}
		if row.Status == model.TaskVideoResultStatusReady {
			attachVideoDeliveryError(c, "video_delivery_signing_failed", "video_delivery_unavailable")
			modelArkVideoError(c, http.StatusServiceUnavailable, "video_delivery_unavailable", "Video delivery storage is unavailable")
			return true
		}
		break
	}
	if !partPresent {
		expected := false
		for _, knownPart := range model.VideoTaskResultParts(task) {
			if part == knownPart {
				expected = true
				break
			}
		}
		if !expected {
			modelArkVideoError(c, http.StatusNotFound, "content_not_found", "Requested content is not available")
			return true
		}
		if task.FinishTime < service.VideoResultSweepWindowStart() {
			attachVideoDeliveryError(c, "video_delivery_outside_registration_window", "video_delivery_unavailable")
			modelArkVideoError(c, http.StatusGone, "video_delivery_unavailable", "Video delivery is unavailable")
			return true
		}
	}
	clienterrlog.MarkVideoDeliveryWaiting(c.Request.Context())
	modelArkVideoError(c, http.StatusConflict, "video_delivery_preparing", "Video result is being prepared for download")
	return true
}
