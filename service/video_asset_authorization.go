package service

import (
	"errors"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/clienterrlog"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

// Check only client input, before signing hosted media or preparing temporary
// images. Provider-created references for this request are never catalogued.
func authorizeUpstreamVideoReferences(c *gin.Context, info *relaycommon.RelayInfo, content []dto.ModelArkVideoContent) *dto.TaskError {
	var refs map[string]string
	for _, item := range content {
		for i, media := range [...]*dto.VideoMediaURL{item.ImageURL, item.VideoURL, item.AudioURL} {
			if media == nil {
				continue
			}
			ref := strings.TrimSpace(media.URL)
			if !strings.HasPrefix(ref, "asset://") || strings.HasPrefix(ref, "asset://"+model.FunCloudHostedAssetIDPrefix) {
				continue
			}
			// Match exactly what is sent. JD opaque IDs can contain trailing spaces.
			id, ok := strings.CutPrefix(media.URL, "asset://")
			kind := [...]string{"image", "video", "audio"}[i]
			if !ok || strings.TrimSpace(id) == "" || item.Type != kind+"_url" || (refs[id] != "" && refs[id] != kind) {
				return rejectVideoAssetReference(c, "upstream_reference_unavailable")
			}
			if refs == nil {
				refs = make(map[string]string)
			}
			refs[id] = kind
		}
	}
	if len(refs) == 0 {
		return nil
	}
	settings := info.ChannelOtherSettings
	if info.ChannelType != constant.ChannelTypeSeedanceLink || settings.VideoUpstreamProtocol == dto.VideoUpstreamProtocolSynlinkVideoV1 || settings.VideoUpstreamProtocol == dto.VideoUpstreamProtocolViduModelArkV3 || settings.AssetUpstreamProtocol == "" || settings.AssetUpstreamProtocol == dto.AssetUpstreamProtocolNone || settings.AssetUpstreamProtocol == dto.AssetUpstreamProtocolFunCloudHosted {
		return rejectVideoAssetReference(c, "unsupported_asset_reference")
	}
	selected := model.Channel{Id: info.ChannelId, Type: info.ChannelType, BaseURL: &info.ChannelBaseUrl, Key: info.ApiKey}
	selected.SetOtherSettings(settings)
	keys, err := selected.AuthorizedVideoAssetKeys(c.Request.Context(), info.UserId, refs)
	if err != nil {
		clienterrlog.Attach(c.Request.Context(), clienterrlog.Report{Stage: "media_validation", Reason: "asset_scope_unavailable"})
		return TaskErrorWrapperLocal(errors.New("asset authorization unavailable"), "internal_error", http.StatusServiceUnavailable)
	}
	if len(keys) == 0 {
		return rejectVideoAssetReference(c, "upstream_reference_unavailable")
	}
	c.Set("authorized_video_asset_keys", keys)
	return nil
}

func rejectVideoAssetReference(c *gin.Context, reason string) *dto.TaskError {
	clienterrlog.Attach(c.Request.Context(), clienterrlog.Report{Stage: "media_validation", Reason: reason})
	return TaskErrorWrapperLocal(errors.New("media reference is not available"), "invalid_video_parameter", http.StatusBadRequest)
}
