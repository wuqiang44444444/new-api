package middleware

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

// AuthorizeAssetModel checks the exact Model used by the selected asset endpoint.
func AuthorizeAssetModel(c *gin.Context, publicModel string) bool {
	if service.ActiveCustomerContract(c) != nil && !authorizeAssetContract(c, publicModel) {
		return false
	}
	if !common.GetContextKeyBool(c, constant.ContextKeyTokenModelLimitEnabled) {
		return true
	}
	allowed, _ := common.GetContextKeyType[map[string]bool](c, constant.ContextKeyTokenModelLimit)
	if !allowed[ratio_setting.FormatMatchingModelName(publicModel)] {
		abortTokenModelAccess(c, publicModel, i18n.T(c, i18n.MsgDistributorTokenModelForbidden, map[string]any{"Model": publicModel}))
		return false
	}
	return true
}
