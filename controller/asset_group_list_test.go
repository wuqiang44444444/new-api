package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestUpstreamAssetGroupActions(t *testing.T) {
	fx := seedanceDraftFixture(t, dto.VideoUpstreamProtocolJDCloudModelArkV3, "sdan-2.5-tdapi")
	scope := setupUpstreamAssetOwner(t, fx.db, fx.channelID, fx.userID)
	var paths []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/v1/asset/CreateAssetGroup":
			fmt.Fprint(w, `{"Result":{"Id":" group "}}`)
		case "/v1/asset/GetAssetGroup":
			fmt.Fprint(w, `{"Result":{"Id":"foreign"}}`)
		default:
			t.Errorf("unexpected upstream request %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	var ch model.Channel
	require.NoError(t, fx.db.First(&ch, fx.channelID).Error)
	ch.BaseURL = &upstream.URL
	ch.SetOtherSettings(dto.ChannelOtherSettings{VideoUpstreamProtocol: dto.VideoUpstreamProtocolJDCloudModelArkV3, AssetUpstreamProtocol: dto.AssetUpstreamProtocolJDCloud, AssetProvider: "tdapi", AssetMinURLTTLSeconds: 60})
	require.NoError(t, fx.db.Save(&ch).Error)
	require.NoError(t, fx.db.Create(&model.ChannelDefaultAssetGroup{ChannelID: ch.Id, ProviderGroupID: "internal"}).Error)
	owner, other := jdAssetTestRouter(fx.userID), jdAssetTestRouter(fx.userID+1)
	request := func(engine *gin.Engine, action, fields string, status int) gjson.Result {
		t.Helper()
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest("POST", "/?Action="+action+"&Version=2024-01-01", strings.NewReader(`{"Model":"customer-video"`+fields+"}")))
		require.Equal(t, status, rec.Code, rec.Body.String())
		assert.NotContains(t, rec.Body.String(), scope)
		assert.NotContains(t, rec.Body.String(), "internal")
		assert.NotContains(t, rec.Body.String(), "foreign")
		if status == 404 {
			assert.Equal(t, "asset_not_found", gjson.Get(rec.Body.String(), "ResponseMetadata.Error.Code").String())
		}
		return gjson.Get(rec.Body.String(), "Result")
	}
	const create = `,"Name":"Demo","Description":"sample"`
	request(owner, "CreateAssetGroup", create, 200)
	request(other, "CreateAssetGroup", create, 503)
	request(other, "GetAssetGroup", `,"Id":" group "`, 404)
	request(owner, "GetAssetGroup", `,"Id":"group"`, 404)
	request(owner, "GetAssetGroup", `,"Id":"legacy"`, 404)
	request(owner, "GetAssetGroup", `,"Id":"internal"`, 404)
	request(owner, "GetAssetGroup", `,"Id":" group "`, 502)
	const asset = `,"Name":"pic","URL":"https://1.1.1.1/a.png","AssetType":"Image","GroupId":`
	request(other, "CreateAsset", asset+`" group "`, 404)
	request(owner, "CreateAsset", asset+`"internal"`, 404)
	request(owner, "CreateAsset", asset+`"legacy"`, 404)
	for _, invalid := range []string{`,"GroupType":"other"`, `,"PageSize":101`, `,"PageNumber":0`, `,"PageSize":"1"`, `,"UserId":"1"`} {
		request(owner, "ListAssetGroups", invalid, 400)
	}
	list := request(owner, "ListAssetGroups", `,"Name":"em","GroupType":"AIGC","PageSize":1`, 200)
	require.EqualValues(t, 1, list.Get("TotalCount").Int())
	assert.Equal(t, " group ", list.Get("Items.0.Id").String())
	assert.Equal(t, "Demo", list.Get("Items.0.Name").String())
	assert.Equal(t, "sample", list.Get("Items.0.Description").String())
	assert.Equal(t, "AIGC", list.Get("Items.0.GroupType").String())
	assert.Positive(t, list.Get("Items.0.CreatedAt").Time().Unix())
	assert.JSONEq(t, `{"PageNumber":1,"PageSize":20,"Items":[],"TotalCount":0}`, request(other, "ListAssetGroups", "", 200).Raw)
	require.NoError(t, fx.db.Model(&model.ChannelAssetScopeIdentity{}).Where("channel_id = ?", ch.Id).Update("identity", "new-tenant").Error)
	request(owner, "GetAssetGroup", `,"Id":" group "`, 404)
	request(owner, "CreateAsset", asset+`" group "`, 404)
	assert.Zero(t, request(owner, "ListAssetGroups", "", 200).Get("TotalCount").Int())
	assert.Equal(t, []string{"/v1/asset/CreateAssetGroup", "/v1/asset/CreateAssetGroup", "/v1/asset/GetAssetGroup"}, paths)
}
