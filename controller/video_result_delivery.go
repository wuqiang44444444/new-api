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
	hasDirectPart := false
	for i := range rows {
		row := &rows[i]
		hasDirectPart = hasDirectPart || row.Status == model.TaskVideoResultStatusOfficial
		switch row.Part {
		case model.TaskVideoResultPartVideo:
			parts.videoURL, parts.status = registeredVideoResult(c, task, row, http.MethodGet)
		case model.TaskVideoResultPartLastFrame:
			frame = row
		}
	}
	// Hosted-only tasks have always exposed the frame after the main video is ready.
	if frame != nil && (parts.status == videoResultDeliveryReady || hasDirectPart) {
		parts.frameURL, _ = registeredVideoResult(c, task, frame, http.MethodGet)
	}
	return parts
}

// Resolve from the durable part registration, including during rollout when
// older tasks and newer direct results coexist.
func registeredVideoResult(c *gin.Context, task *model.Task, row *model.TaskVideoResultObject, method string) (string, string) {
	switch row.Status {
	case model.TaskVideoResultStatusOfficial:
		raw, expiry := task.OfficialVideoResult(row.Part)
		if raw != "" && (expiry == 0 || time.Now().Unix() < expiry) {
			return raw, videoResultDeliveryReady
		}
		return "", videoResultDeliveryUnavailable
	case model.TaskVideoResultStatusReady:
		raw, _, err := service.PresignVideoResultDownload(c.Request.Context(), row, method)
		if err == nil {
			return raw, videoResultDeliveryReady
		}
	case model.TaskVideoResultStatusUnavailable:
		return "", videoResultDeliveryUnavailable
	}
	return "", videoResultDeliveryPreparing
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

// serveVideoResultDelivery serves authorized GET/HEAD requests according to
// the delivery decision recorded for the requested part.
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
	partPresent, waiting := false, false
	for i := range rows {
		row := &rows[i]
		if row.Part != part {
			continue
		}
		partPresent = true
		raw, status := registeredVideoResult(c, task, row, c.Request.Method)
		switch status {
		case videoResultDeliveryReady:
			if row.Status == model.TaskVideoResultStatusOfficial && c.Request.Method == http.MethodHead {
				serveOfficialVideoResultHead(c, raw)
			} else {
				c.Header("Location", raw)
				c.Status(http.StatusFound)
				c.Writer.WriteHeaderNow()
			}
			return true
		case videoResultDeliveryUnavailable:
			attachVideoDeliveryError(c, "video_delivery_unavailable", "video_delivery_unavailable")
			modelArkVideoError(c, http.StatusGone, "video_delivery_unavailable", "Video delivery is unavailable")
			return true
		}
		if row.Status == model.TaskVideoResultStatusReady {
			attachVideoDeliveryError(c, "video_delivery_signing_failed", "video_delivery_unavailable")
			modelArkVideoError(c, http.StatusServiceUnavailable, "video_delivery_unavailable", "Video delivery storage is unavailable")
			return true
		}
		waiting = row.Status == model.TaskVideoResultStatusPending || row.Status == model.TaskVideoResultStatusTransferring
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
		waiting = true
	}
	if waiting {
		clienterrlog.MarkVideoDeliveryWaiting(c.Request.Context())
	} else {
		attachVideoDeliveryError(c, "video_delivery_invalid_object_state", "video_delivery_preparing")
	}
	modelArkVideoError(c, http.StatusConflict, "video_delivery_preparing", "Video result is being prepared for download")
	return true
}
