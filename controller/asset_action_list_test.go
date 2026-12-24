package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestUpstreamListFilters(t *testing.T) {
	fx := seedanceDraftFixture(t, dto.VideoUpstreamProtocolJDCloudModelArkV3, "sdan-2.5-tdapi")
	scope := setupUpstreamAssetOwner(t, fx.db, fx.channelID, fx.userID)
	var ch model.Channel
	require.NoError(t, fx.db.First(&ch, fx.channelID).Error)
	ch.SetOtherSettings(dto.ChannelOtherSettings{VideoUpstreamProtocol: dto.VideoUpstreamProtocolJDCloudModelArkV3, AssetUpstreamProtocol: dto.AssetUpstreamProtocolJDCloud, AssetProvider: "tdapi", AssetMinURLTTLSeconds: 60})
	require.NoError(t, fx.db.Save(&ch).Error)
	for _, row := range []struct {
		group, id, status, media string
		owner                    int
		created, provider        int64
	}{
		{" g ", "first", "ready", "image", fx.userID, 1797996942, 10000001},
		{"G", "second", "processing", "audio", fx.userID, 10, 10000002},
		{"third", "third", "failed", "video", fx.userID, 20, 0},
		{"foreign", "foreign", "ready", "image", fx.userID + 1, 40, 0},
	} {
		times := model.AssetTimes{ProviderCreateTime: row.provider}
		require.NoError(t, ch.RegisterCustomerGroup(row.owner, scope, model.AssetGroupSummary{ID: row.group, Name: "Photo", CreatedAt: row.created, AssetTimes: times}, ""))
		require.NoError(t, model.RecordUpstreamAsset(row.owner, scope, model.AssetSummary{ID: row.id, Name: "Photo", GroupID: row.group, MediaType: row.media, Status: row.status, CreatedAt: row.created, AssetTimes: times}))
	}
	require.NoError(t, model.RecordUpstreamAsset(fx.userID, "different-scope", model.AssetSummary{ID: "hidden", Name: "Photo", GroupID: "G", MediaType: "image", Status: "ready"}))
	require.NoError(t, model.RecordUpstreamAsset(fx.userID, scope, model.AssetSummary{ID: "default", GroupID: "", MediaType: "image", Status: "ready"}))
	require.NoError(t, model.RecordAssetVerificationOwner(fx.userID, scope, "session"))
	require.NoError(t, ch.RegisterCustomerGroup(fx.userID, scope, model.AssetGroupSummary{ID: "real"}, "session"))
	require.NoError(t, model.RecordUpstreamAsset(fx.userID, scope, model.AssetSummary{ID: "portrait", GroupID: "real", MediaType: "image", Status: "ready"}))

	engine := jdAssetTestRouter(fx.userID)
	request := func(action, fields string, status int) gjson.Result {
		t.Helper()
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/?Action="+action+"&Version=2024-01-01", strings.NewReader(`{"Model":"customer-video",`+fields+`}`)))
		require.Equal(t, status, rec.Code, rec.Body.String())
		if status == 400 {
			assert.Equal(t, "invalid_request", gjson.GetBytes(rec.Body.Bytes(), "ResponseMetadata.Error.Code").String())
		}
		return gjson.GetBytes(rec.Body.Bytes(), "Result")
	}
	for _, tc := range []struct{ action, first, second, third string }{
		{"ListAssetGroups", " g ", "G", "third"},
		{"ListAssets", "first", "second", "third"},
	} {
		const filter = `"Filter":{"GroupType":"AIGC","GroupIds":[" g ","G","foreign","missing","G"],"Name":"hoT"}`
		asc := request(tc.action, filter+`,"MaxResults":1,"SortBy":"CreateTime","SortOrder":"Asc","ProjectName":"default"`, 200)
		assert.EqualValues(t, 2, asc.Get("TotalCount").Int())
		assert.EqualValues(t, 1, asc.Get("PageSize").Int())
		assert.Equal(t, tc.first, asc.Get("Items.0.Id").String())
		assert.Equal(t, "2026-12-23T03:35:42Z", asc.Get("Items.0.CreatedAt").String())
		assert.Equal(t, "1970-01-01T00:00:10.000001Z", asc.Get("Items.0.CreateTime").String())
		assert.Equal(t, tc.second, request(tc.action, filter+`,"PageSize":1,"PageNumber":2,"SortOrder":"Asc"`, 200).Get("Items.0.Id").String())
		assert.Equal(t, tc.second, request(tc.action, filter+`,"SortOrder":"Desc"`, 200).Get("Items.0.Id").String())
		assert.Equal(t, tc.first, request(tc.action, `"Name":"Photo","PageSize":1`, 200).Get("Items.0.Id").String())
		all := request(tc.action, `"Filter":{"GroupType":"AIGC","Name":"Photo"}`, 200)
		assert.EqualValues(t, 3, all.Get("TotalCount").Int())
		assert.Equal(t, tc.third, all.Get("Items.0.Id").String())
		assert.Equal(t, "1970-01-01T00:00:20Z", all.Get("Items.0.CreatedAt").String())
		assert.False(t, all.Get("Items.0.CreateTime").Exists())
		assert.False(t, all.Get("Items.0.UpdateTime").Exists())
		assert.Zero(t, request(tc.action, `"Filter":{"GroupIds":["g","foreign"]}`, 200).Get("TotalCount").Int())
		for _, invalid := range []string{
			`"Filter":null`, `"Filter":[]`, `"Filter":{"GroupIds":[]}`, `"Filter":{"GroupIds":"G"}`, `"Filter":{"GroupIds":["G",null]}`,
			`"Filter":{"GroupIds":[" "]}`, `"Filter":{"GroupIds":[` + strings.Repeat(`"G",`, 100) + `"G"]}`,
			`"Filter":{"GroupType":"invalid"}`, `"Filter":{"UserId":"1"}`, `"Filter":{"Name":"a","Name":"b"}`,
			`"Filter":{"Name":"a\u0000b"}`, `"Filter":{"GroupIds":["G"],"GroupIds":["third"]}`,
			`"Name":"a","Filter":{"Name":"a"}`, `"MaxResults":1,"PageSize":2`, `"MaxResults":1.0`, `"MaxResults":"1"`, `"MaxResults":0`, `"MaxResults":101`,
			`"SortBy":"id DESC"`, `"SortOrder":"ASC"`, `"ProjectName":"other"`, `"NextToken":"bad"`,
		} {
			request(tc.action, invalid, 400)
		}
	}
	request("ListAssetGroups", `"GroupType":"AIGC","Filter":{"GroupType":"AIGC"}`, 400)
	request("ListAssetGroups", `"Filter":{"Statuses":["Active"]}`, 400)
	request("GetAsset", `"Filter":{}`, 400)
	request("ListAssets", `"GroupId":"G","Filter":{"GroupIds":["G"]}`, 400)
	request("ListAssets", `"Status":"Active","Filter":{"Statuses":["Active"]}`, 400)
	request("ListAssets", `"Filter":{"Statuses":["deleted"]}`, 400)
	request("ListAssets", `"Filter":{"AssetTypes":["Unknown"]}`, 400)
	real := request("ListAssets", `"Filter":{"GroupType":"RealPerson","AssetType":"Image","Status":"Active"}`, 200)
	assert.EqualValues(t, 1, real.Get("TotalCount").Int())
	assert.Equal(t, "portrait", real.Get("Items.0.Id").String())
	ordinary := request("ListAssets", `"Filter":{"GroupType":"AIGC","Statuses":["Active","Processing"],"AssetTypes":["Image","Audio"]}`, 200)
	assert.EqualValues(t, 3, ordinary.Get("TotalCount").Int())
	assert.Contains(t, ordinary.Get("Items.#.Id").String(), "default")
	assert.EqualValues(t, 1, request("ListAssets", `"Filter":{"AssetTypes":["Video"]}`, 200).Get("TotalCount").Int())
	processing := request("ListAssets", `"Filter":{"Statuses":["Processing"]}`, 200)
	assert.EqualValues(t, 1, processing.Get("TotalCount").Int())
	assert.Equal(t, "second", processing.Get("Items.0.Id").String())

	// Equal creation times must not cause a row to repeat or disappear across pages.
	for _, table := range []any{&model.UpstreamAsset{}, &model.UpstreamAssetGroup{}} {
		require.NoError(t, fx.db.Model(table).Where("user_id = ? AND scope = ?", fx.userID, scope).Update("provider_create_time", 10000001).Error)
	}
	for action, ids := range map[string][]string{"ListAssets": {"first", "second"}, "ListAssetGroups": {" g ", "G"}} {
		const tied = `"Filter":{"GroupIds":[" g ","G"]},"MaxResults":1,`
		for _, order := range []string{"Asc", "Desc"} {
			query := tied + `"SortOrder":"` + order + `","PageNumber":`
			first := request(action, query+"1", 200).Get("Items.0.Id").String()
			second := request(action, query+"2", 200).Get("Items.0.Id").String()
			assert.ElementsMatch(t, ids, []string{first, second})
		}
	}
}
