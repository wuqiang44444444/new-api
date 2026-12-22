package controller

import (
	"errors"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// Read the current setting for the authenticated Key before returning account totals.
func apiKeyUserQuotaQueryAllowed(c *gin.Context) (bool, error) {
	token, err := model.GetTokenByIds(c.GetInt("token_id"), c.GetInt("id"))
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && token.Status == common.TokenStatusDisabled) {
		return false, model.ErrTokenInvalid
	}
	if err != nil {
		return false, err
	}
	return token.AllowUserQuotaQuery, nil
}

func requireAPIKeyUserQuotaQuery(c *gin.Context, openAIResponse bool) bool {
	allowed, err := apiKeyUserQuotaQueryAllowed(c)
	if allowed {
		return true
	}
	status, key, code := http.StatusForbidden, i18n.MsgAPIKeyUserQuotaQueryDisabled, "API_KEY_USER_QUOTA_QUERY_DISABLED"
	if errors.Is(err, model.ErrTokenInvalid) {
		status, key, code = http.StatusUnauthorized, i18n.MsgTokenInvalid, "invalid_api_key"
	} else if err != nil {
		status, key, code = http.StatusInternalServerError, i18n.MsgDatabaseError, "database_error"
	}
	message := common.TranslateMessage(c, key)
	if openAIResponse {
		c.JSON(status, gin.H{"error": types.OpenAIError{Message: message, Type: "new_api_error", Code: code}})
	} else {
		common.ApiErrorStatus(c, status, errors.New(message), gin.H{"code": code})
	}
	return false
}
