package controller

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func prepareSeedanceChannel(c *gin.Context, ch, previous *model.Channel, credential *dto.ChannelAssetCredentialInput, unchanged, replace bool) bool {
	if ch.Type != constant.ChannelTypeSeedanceLink && (previous == nil || previous.Type != constant.ChannelTypeSeedanceLink) {
		return true
	}
	key := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	if key == "" {
		key = uuid.NewString()
	}
	op := model.SeedanceDigest(strconv.Itoa(c.GetInt("id")), c.Request.Method, c.Request.URL.Path, key, strconv.Itoa(ch.Id))
	version := strings.Trim(c.GetHeader("If-Match"), `"`)
	intent := model.SeedanceWriteFingerprint(c.GetString("seedance_save_intent"), c.Request.URL.Query().Encode(), version, c.Request.Method, c.Request.URL.Path)
	id, err := service.PrepareSeedanceSave(c.Request.Context(), ch, previous, credential, unchanged, replace, op, intent, version, func() bool {
		if !bulkPermission(c, authz.ChannelOperate) {
			return false
		}
		if previous == nil {
			return bulkPermission(c, authz.ChannelSensitiveWrite)
		}
		if c.Request.Method == http.MethodPut {
			return bulkPermission(c, authz.ChannelWrite) && (!c.GetBool("seedance_sensitive_write") || bulkPermission(c, authz.ChannelSensitiveWrite))
		}
		return true
	})
	if err != nil {
		if errors.Is(err, model.ErrDefaultAssetGroupBusy) || errors.Is(err, model.ErrSeedanceSaveConflict) {
			c.JSON(http.StatusConflict, gin.H{"success": false, "message": err.Error(), "request_id": op})
			return false
		}
		if respondAssetTenantMutationError(c, err) {
			return false
		}
		if errors.Is(err, service.ErrSeedanceOperate) {
			common.ApiErrorT(c, "Unauthorized, insufficient privileges")
			return false
		}
		if ch.SeedanceSave != nil && ch.SeedanceSave.PendingOperation != "" {
			op = ch.SeedanceSave.PendingOperation
		}
		if errors.Is(err, model.ErrSeedanceGroupUnconfirmed) || errors.Is(err, service.ErrAssetUpstreamError) || errors.Is(err, service.ErrAssetUpstreamUnavailable) {
			c.JSON(http.StatusConflict, gin.H{"success": false, "message": "Default group preparation failed. Configuration was not saved.", "error_code": "default_asset_group_unconfirmed", "request_id": op})
			return false
		}
		common.ApiError(c, err)
		return false
	}
	if id > 0 {
		seedanceReceipt(c, id)
		return false
	}
	return true
}

func seedanceSaveResolved(c *gin.Context, ch *model.Channel) bool {
	if ch.SeedanceSave == nil {
		return false
	}
	id, err := ch.SeedanceSave.Result()
	if err != nil {
		c.JSON(http.StatusConflict, gin.H{"success": false, "error_code": "save_unconfirmed", "message": "Save result pending confirmation", "request_id": ch.SeedanceSave.Receipt.Operation})
		return true
	}
	if id == 0 {
		return false
	}
	model.InitChannelCache()
	seedanceReceipt(c, id)
	return true
}

func seedanceReceipt(c *gin.Context, id int) {
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": gin.H{"id": id, "ids": []int{id}, "results": []gin.H{{"input_index": 0, "channel_id": id}}}})
}

func seedanceActivationAudit(c *gin.Context, status int, ids []int, tag string) (model.ChannelStatusAudit, bool) {
	audit := service.ChannelStatusAuditForRequest(c, nil)
	if status != common.ChannelStatusEnabled {
		return audit, true
	}
	channels, err := model.SeedanceActivationCandidates(ids, tag)
	if err != nil {
		common.ApiError(c, err)
		return audit, false
	}
	if slices.ContainsFunc(channels, func(ch model.Channel) bool { return ch.Type == constant.ChannelTypeSeedanceLink }) {
		if err := model.ValidateStandardVideoActivation(channels,ids,tag); err != nil {
			common.ApiError(c, err)
			return audit, false
		}
	}
	audit.SeedanceSaves = make(map[int]*model.SeedanceSave)
	for i := range channels {
		previous := channels[i]
		if previous.Status == status || previous.Type != constant.ChannelTypeSeedanceLink {
			continue
		}
		channels[i].Status = status
		if !prepareSeedanceChannel(c, &channels[i], &previous, nil, false, false) {
			return audit, false
		}
		audit.SeedanceSaves[previous.Id] = channels[i].SeedanceSave
	}
	return audit, true
}

func prepareSeedanceTagEdit(c *gin.Context, tag ChannelTag) (map[int]*model.SeedanceSave, bool) {
	if tag.ModelMapping == nil && (tag.Models == nil || *tag.Models == "") && (tag.Groups == nil || *tag.Groups == "") {
		return nil, true
	}
	channels, err := model.SeedanceActivationCandidates(nil, tag.Tag)
	if err != nil {
		common.ApiError(c, err)
		return nil, false
	}
	saves := make(map[int]*model.SeedanceSave)
	for _, old := range channels {
		if old.Type != constant.ChannelTypeSeedanceLink {
			continue
		}
		candidate := old
		if tag.Models != nil && *tag.Models != "" {
			candidate.Models = *tag.Models
		}
		if tag.Groups != nil && *tag.Groups != "" {
			candidate.Group = *tag.Groups
		}
		if tag.ModelMapping != nil {
			candidate.ModelMapping = tag.ModelMapping
		}
		if !prepareSeedanceChannel(c, &candidate, &old, nil, false, false) {
			return nil, false
		}
		saves[old.Id] = candidate.SeedanceSave
	}
	return saves, true
}

func seedanceEditorChannel(id int) (*model.Channel, string, error) {
	ch, err := model.GetChannelById(id, false)
	if err != nil || ch.Type != constant.ChannelTypeSeedanceLink {
		return ch, "", err
	}
	ch, err = model.GetChannelById(id, true)
	if err != nil {
		return nil, "", err
	}
	revision := ch.SeedanceSaveRevision()
	ch.Key = ""
	return ch, revision, nil
}
