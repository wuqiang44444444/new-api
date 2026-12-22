package controller

import (
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestContractPluginReadFiltersModelsAndDeniesOpaqueReads(t *testing.T) {
	_, user, contract := setupCustomerContractControllerDB(t)
	plugin, err := jsplugin.CompilePlugin(`
export const meta={apiVersion:1,key:"catalog",name:"Catalog",version:"1.0.0",author:{name:"test"},
 relay:[{incoming_path:"/v1/chat/completions",upstream_path:"/chat",models:["contract-model"]}],routes:[{method:"GET",path:"/vendor/models",type:"read",source:"models",render:"list"},
 {method:"GET",path:"/vendor/voices",type:"read",source:"upstream",build:"voices",render:"list"}]};
export const native={list(ctx,data){return data},voices(){return {path:"/voices"}}};`, jsplugin.Options{})
	require.NoError(t, err)
	var channel model.Channel
	require.NoError(t, model.DB.Where("name = ?", "contract-api-channel").First(&channel).Error)
	channel.Type = constant.ChannelTypeTaskPlugin
	channel.Models = "contract-model,outside-model"
	channel.SetSetting(dto.ChannelSettings{TaskPluginKey: "catalog"})
	require.NoError(t, model.DB.Save(&channel).Error)
	require.NoError(t, model.DB.Create(&model.Ability{ChannelId: channel.Id, Group: channel.Group, Enabled: true, Model: "outside-model"}).Error)
	model.InitChannelCache()
	for _, route := range plugin.Meta.Routes {
		c, rec := customerContractTokenContext(http.MethodGet, route.Path, user, contract.Id)
		c.Set(jsplugin.ContextKeyPinnedRoute, jsplugin.PinnedRoute{Plugin: plugin, Route: route})
		ReadPluginResource(c)
		if route.Source == "models" {
			require.Equal(t, http.StatusOK, rec.Code)
			assert.JSONEq(t, `[{"id":"contract-model","supportsChat":true}]`, rec.Body.String())
		} else {
			assert.Equal(t, http.StatusForbidden, rec.Code)
		}
	}
}
