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

func TestUpstreamAssetOwnershipLifecycle(t *testing.T) {
	fx := seedanceDraftFixture(t, dto.VideoUpstreamProtocolMoxingModelArkV1, "test-model")
	scope := setupUpstreamAssetOwner(t, fx.db, fx.channelID, fx.userID)
	var calls []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.URL.Path)
		switch {
		case strings.Contains(r.URL.Path, "/outage/delete"):
			w.WriteHeader(503)
			fmt.Fprint(w, `{"error":"private"}`)
		case strings.Contains(r.URL.Path, "/gone/delete"):
			w.WriteHeader(404)
			fmt.Fprint(w, `{"error":{"message":"private"}}`)
		case strings.HasSuffix(r.URL.Path, "/update"), strings.HasSuffix(r.URL.Path, "/delete"):
			fmt.Fprint(w, `{"Result":{}}`)
		default:
			fmt.Fprint(w, `{"Result":{"Id":"created","Status":"Active","URL":"private"}}`)
		}
	}))
	defer upstream.Close()
	var ch model.Channel
	require.NoError(t, fx.db.First(&ch, fx.channelID).Error)
	ch.BaseURL = &upstream.URL
	ch.SetOtherSettings(dto.ChannelOtherSettings{VideoUpstreamProtocol: dto.VideoUpstreamProtocolMoxingModelArkV1, AssetUpstreamProtocol: dto.AssetUpstreamProtocolMoxingVolcAssetsV1, AssetMinURLTTLSeconds: 60})
	require.NoError(t, fx.db.Save(&ch).Error)
	require.NoError(t, ch.RegisterCustomerGroup(fx.userID, scope, model.AssetGroupSummary{ID: "g", Name: "group"}, ""))
	require.NoError(t, ch.RegisterCustomerGroup(fx.userID+1, scope, model.AssetGroupSummary{ID: "other", Name: "group"}, ""))
	owner, other := jdAssetTestRouter(fx.userID), jdAssetTestRouter(fx.userID+1)
	request := func(engine *gin.Engine, action, fields string, status int) gjson.Result {
		t.Helper()
		res := httptest.NewRecorder()
		engine.ServeHTTP(res, httptest.NewRequest("POST", "/?Action="+action+"&Version=2024-01-01", strings.NewReader(`{"Model":"customer-video"`+fields+"}")))
		require.Equal(t, status, res.Code, res.Body.String())
		assert.NotContains(t, res.Body.String(), "private")
		assert.NotContains(t, res.Body.String(), scope)
		if status == 404 {
			assert.Equal(t, "asset_not_found", gjson.Get(res.Body.String(), "ResponseMetadata.Error.Code").String())
		}
		return gjson.Get(res.Body.String(), "Result")
	}
	const id = `,"Id":"created"`
	const create = `,"Name":"first","AssetType":"Image","GroupId":"g","URL":"https://1.1.1.1/private.png"`
	request(owner, "CreateAsset", create, 200)
	for _, op := range []string{"GetAsset", "UpdateAsset", "DeleteAsset"} {
		extra := ""
		if op == "UpdateAsset" {
			extra = `,"Name":"renamed"`
		}
		request(other, op, id+extra, 404)
		request(owner, op, `,"Id":"legacy"`+extra, 404)
	}
	for _, fields := range []string{`,"PageSize":0`, `,"PageSize":101`, `,"PageSize":"1"`, `,"PageSize":null`, `,"PageNumber":1.5`, `,"PageNumber":1,"PageNumber":2`, `,"UserId":"7"`, `,"Status":"deleted"`} {
		request(owner, "ListAssets", fields, 400)
	}
	assert.JSONEq(t, `{"PageNumber":1,"PageSize":20,"Items":[],"TotalCount":0}`, request(other, "ListAssets", "", 200).Raw)
	require.Len(t, calls, 1)
	request(owner, "GetAsset", id, 200)
	request(owner, "UpdateAsset", id+`,"Name":"renamed"`, 200)
	list := request(owner, "ListAssets", `,"Name":"name","GroupId":"g","Status":"Active","AssetType":"Image","PageSize":1`, 200)
	assert.EqualValues(t, 1, list.Get("TotalCount").Int())
	assert.Equal(t, "created", list.Get("Items.0.Id").String())
	assert.Equal(t, "renamed", list.Get("Items.0.Name").String())
	assert.Positive(t, list.Get("Items.0.CreatedAt").Time().Unix())
	assert.False(t, list.Get("Items.0.URL").Exists())
	request(other, "CreateAsset", create, 404)
	request(other, "CreateAsset", strings.Replace(create, `"GroupId":"g"`, `"GroupId":"other"`, 1), 503)
	request(other, "GetAsset", id, 404)
	request(owner, "DeleteAsset", id, 200)
	request(owner, "GetAsset", id, 404)
	assert.Zero(t, request(owner, "ListAssets", "", 200).Get("TotalCount").Int())
	require.Len(t, calls, 5)
	for _, recordID := range []string{"outage", "gone"} {
		require.NoError(t, model.RecordUpstreamAsset(fx.userID, scope, model.AssetSummary{ID: recordID, Status: "ready"}))
	}
	request(owner, "DeleteAsset", `,"Id":"outage"`, 502)
	// Moxing treats a provider 404 as an idempotent delete. Subsequent
	// calls must stop locally, before reaching the provider.
	request(owner, "DeleteAsset", `,"Id":"gone"`, 200)
	request(owner, "DeleteAsset", `,"Id":"gone"`, 404)
	remaining := request(owner, "ListAssets", "", 200)
	assert.EqualValues(t, 1, remaining.Get("TotalCount").Int())
	assert.Equal(t, "outage", remaining.Get("Items.0.Id").String())
	require.Len(t, calls, 7)
	require.NoError(t, model.RecordUpstreamAsset(fx.userID, scope, model.AssetSummary{ID: "old", Status: "ready"}))
	require.NoError(t, fx.db.Model(&model.ChannelAssetScopeIdentity{}).Where("channel_id = ?", ch.Id).Update("identity", "different-tenant").Error)
	request(owner, "GetAsset", `,"Id":"old"`, 404)
	assert.Zero(t, request(owner, "ListAssets", "", 200).Get("TotalCount").Int())
	require.NoError(t, fx.db.Where("channel_id = ?", ch.Id).Delete(&model.ChannelAssetScopeIdentity{}).Error)
	request(owner, "ListAssets", "", 503)
	request(owner, "GetAsset", id, 503)
	request(owner, "CreateAsset", create, 503)
	require.Len(t, calls, 7)
}
