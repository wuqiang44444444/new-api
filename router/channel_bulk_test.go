package router

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChannelBulkSensitiveRoutes(t *testing.T) {
	assertChannelRoutePermission(t, http.MethodPost, "/bulk", authz.ChannelSensitiveWrite, controller.ApplyChannelBulk)
	assertChannelRoutePermission(t, http.MethodPost, "/batch/proxy", authz.ChannelSensitiveWrite, controller.BatchSetChannelProxy)
	assertChannelRoutePermission(t, http.MethodPost, "/batch/request-settings", authz.ChannelSensitiveWrite, controller.BatchSetChannelRequestSettings)
}

func TestChannelBulkLifecycleIsolatedFromOrdinaryChannel(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.AuditLog{}))
	root := model.User{Username: "channel-owner", AffCode: "chnqa", Role: common.RoleRootUser, Group: "default", Status: common.UserStatusEnabled, AuthVersion: 1}
	require.NoError(t, model.DB.Create(&root).Error)
	session, err := service.CreateLoginSession(root.Id, "password", "", "")
	require.NoError(t, err)
	engine := gin.New()
	SetApiRouter(engine)
	request := func(method, path string, body gin.H) []byte {
		t.Helper()
		payload, err := common.Marshal(body)
		require.NoError(t, err)
		req := httptest.NewRequest(method, "/api/channel/"+path, bytes.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+session.AccessToken)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code)
		require.NotContains(t, w.Body.String(), "private-fixture")
		return w.Body.Bytes()
	}
	type result struct {
		Success bool `json:"success"`
		Results []struct {
			ID int `json:"id"`
		} `json:"results"`
	}
	post := func(path string, body gin.H) result {
		t.Helper()
		var r result
		require.NoError(t, common.Unmarshal(request(http.MethodPost, path, body), &r))
		return r
	}
	ordinary := &model.Channel{Type: 1, Status: common.ChannelStatusEnabled, Name: "ordinary", Key: "private-fixture", Models: "other", Group: "default"}
	require.NoError(t, ordinary.Insert())
	original, err := model.GetChannelById(ordinary.Id, true)
	require.NoError(t, err)
	batch := post("bulk", gin.H{"items": []gin.H{
		{"action": "create", "type": 3, "name": "batch-azure", "models": []string{"one", "two"}, "other": "v1", "base_url": "https://azure.invalid", "key": "private-fixture", "priority": 4, "weight": 7},
		{"action": "create", "type": 14, "name": "batch-claude", "models": []string{"three"}, "key": "private-fixture"},
	}})
	require.True(t, batch.Success)
	require.Len(t, batch.Results, 2)
	ids := []int{batch.Results[0].ID, batch.Results[1].ID}
	assert.False(t, post("status/batch", gin.H{"ids": ids, "status": common.ChannelStatusEnabled}).Success)
	require.True(t, post("batch/proxy", gin.H{"ids": ids, "proxy": "http://localhost:8080"}).Success)
	require.True(t, post("batch/request-settings", gin.H{"ids": ids, "fields": gin.H{"response_usage_filters": []string{"usage.cost"}}}).Success)
	pending := func(path string) map[int]string {
		t.Helper()
		var r struct {
			Data struct {
				Items []model.Channel `json:"items"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(request(http.MethodGet, path, nil), &r))
		versions := map[int]string{}
		for _, ch := range r.Data.Items {
			require.NotEmpty(t, ch.ReviewVersion)
			require.Equal(t, model.ChannelReviewPending, ch.ReviewStatus)
			require.Equal(t, common.ChannelStatusManuallyDisabled, ch.Status)
			versions[ch.Id] = ch.ReviewVersion
		}
		return versions
	}
	versions := pending("?status=pending")
	require.Len(t, versions, 2)
	require.Equal(t, versions, pending("search?keyword=batch&status=pending"))
	require.True(t, post("batch/proxy", gin.H{"ids": ids[1:], "clear": true}).Success)
	approve := func(v map[int]string) bool {
		return post("bulk/review", gin.H{"ids": ids, "versions": v, "decision": "approve"}).Success
	}
	assert.False(t, approve(versions))
	fresh := pending("?status=pending")
	require.Len(t, fresh, 2)
	assert.Equal(t, versions[ids[0]], fresh[ids[0]])
	assert.NotEqual(t, versions[ids[1]], fresh[ids[1]])
	require.True(t, approve(fresh))
	assert.Empty(t, pending("?status=pending"))
	for _, status := range []int{common.ChannelStatusManuallyDisabled, common.ChannelStatusEnabled} {
		require.True(t, post("status/batch", gin.H{"ids": ids, "status": status}).Success)
		var count int64
		require.NoError(t, model.DB.Model(&model.Ability{}).Where("channel_id IN ? AND enabled = ?", ids, status == common.ChannelStatusEnabled).Count(&count).Error)
		assert.EqualValues(t, 3, count)
	}
	for i, id := range ids {
		ch, err := model.GetChannelById(id, false)
		require.NoError(t, err)
		assert.Equal(t, model.ChannelReviewApproved, ch.ReviewStatus)
		assert.Equal(t, []string{"http://localhost:8080", ""}[i], ch.GetSetting().Proxy)
		assert.Equal(t, []string{"usage.cost"}, ch.GetSetting().ResponseUsageFilters)
	}
	after, err := model.GetChannelById(ordinary.Id, true)
	require.NoError(t, err)
	assert.True(t, reflect.DeepEqual(original, after), "unselected channel configuration must not change")
	require.True(t, post("status/batch", gin.H{"ids": []int{ordinary.Id}, "status": common.ChannelStatusManuallyDisabled}).Success)
	require.True(t, post("status/batch", gin.H{"ids": []int{ordinary.Id}, "status": common.ChannelStatusEnabled}).Success)
}

func TestChannelReviewRequiresPrivilegedSession(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.AuditLog{}))
	root := model.User{Username: "reviewer", AffCode: "review", Role: common.RoleRootUser, Group: "default", Status: common.UserStatusEnabled, AuthVersion: 1}
	require.NoError(t, model.DB.Create(&root).Error)
	session, err := service.CreateLoginSession(root.Id, "password", "", "")
	require.NoError(t, err)
	suffix, err := common.GenerateRandomCharsKey(43)
	require.NoError(t, err)
	raw := model.AccessTokenPrefix + suffix
	token := model.UserAccessToken{Name: "import", TokenHash: model.AccessTokenFingerprint(raw), TokenHint: model.AccessTokenHint(raw)}
	require.NoError(t, token.SetScopes([]string{"channel:sensitive_write", "channel:operate", "channel:read"}))
	require.NoError(t, model.CreateUserAccessToken(root.Id, &token, service.AccessTokenMaxPerUser))
	engine := gin.New()
	SetApiRouter(engine)
	type response struct {
		Success bool `json:"success"`
		Results []struct {
			ID           int    `json:"id"`
			ReviewStatus string `json:"review_status"`
		} `json:"results"`
	}
	post := func(path, credential string, body gin.H, status int) response {
		t.Helper()
		data, err := common.Marshal(body)
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/api/channel/"+path, bytes.NewReader(data))
		req.Header.Set("Content-Type", "application/json")
		if credential != "" {
			req.Header.Set("Authorization", "Bearer "+credential)
		}
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		require.Equal(t, status, w.Code)
		var out response
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &out))
		return out
	}
	body := gin.H{"items": []gin.H{{"action": "create", "type": 1, "name": "import", "models": []string{"alpha"}, "key": "private-fixture", "enabled": true}}}
	post("bulk", "", body, 401)
	readSuffix, err := common.GenerateRandomCharsKey(43)
	require.NoError(t, err)
	readRaw := model.AccessTokenPrefix + readSuffix
	readOnly := model.UserAccessToken{Name: "read-only", TokenHash: model.AccessTokenFingerprint(readRaw), TokenHint: model.AccessTokenHint(readRaw)}
	require.NoError(t, readOnly.SetScopes([]string{"channel:read"}))
	require.NoError(t, model.CreateUserAccessToken(root.Id, &readOnly, service.AccessTokenMaxPerUser))
	post("bulk", readRaw, body, 403)
	var imported int64
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("name = ?", "import").Count(&imported).Error)
	assert.Zero(t, imported)
	out := post("bulk", raw, body, 200)
	require.True(t, out.Success)
	require.Len(t, out.Results, 1)
	id := out.Results[0].ID
	assert.Equal(t, "pending", out.Results[0].ReviewStatus)
	listPending := func() string {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/api/channel/?status=pending", nil)
		req.Header.Set("Authorization", "Bearer "+session.AccessToken)
		engine.ServeHTTP(w, req)
		require.Equal(t, 200, w.Code)
		require.NotContains(t, w.Body.String(), "private-fixture")
		var result struct {
			Data struct {
				Items []model.Channel `json:"items"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &result))
		require.Len(t, result.Data.Items, 1)
		require.NotEmpty(t, result.Data.Items[0].ReviewVersion)
		return result.Data.Items[0].ReviewVersion
	}
	versions := map[int]string{id: listPending()}
	review := gin.H{"ids": []int{id}, "versions": versions, "decision": "approve"}
	settings := gin.H{"ids": []int{id}, "fields": gin.H{"response_usage_filters": []string{"usage.cost"}}}
	post("batch/request-settings", "", settings, http.StatusUnauthorized)
	post("batch/request-settings", readRaw, settings, http.StatusForbidden)
	assert.False(t, post("batch/request-settings", raw, settings, http.StatusOK).Success)
	assert.True(t, post("batch/request-settings", session.AccessToken, settings, http.StatusOK).Success)
	assert.False(t, post("bulk/review", session.AccessToken, review, http.StatusOK).Success)
	versions[id] = listPending()
	assert.True(t, post("batch/proxy", session.AccessToken, gin.H{"ids": []int{id}, "proxy": "http://localhost:8080"}, http.StatusOK).Success)
	assert.False(t, post("bulk/review", session.AccessToken, review, http.StatusOK).Success)
	versions[id] = listPending()
	post("bulk/review", "", review, 401)
	post("bulk/review", raw, review, 403)
	admin := model.User{Username: "ordinary", AffCode: "ordinary", Role: common.RoleAdminUser, Group: "default", Status: common.UserStatusEnabled, AuthVersion: 1}
	require.NoError(t, model.DB.Create(&admin).Error)
	adminSession, err := service.CreateLoginSession(admin.Id, "password", "", "")
	require.NoError(t, err)
	post("bulk/review", adminSession.AccessToken, review, 403)
	for _, invalid := range []gin.H{
		{"ids": []int{id}, "versions": versions},
		{"ids": []int{id}, "versions": versions, "decision": "reject"},
		{"ids": []int{id}, "versions": versions, "decision": "approve", "reason": "unexpected"},
	} {
		assert.False(t, post("bulk/review", session.AccessToken, invalid, 200).Success)
	}
	assert.Equal(t, versions[id], listPending())
	assert.False(t, post("copy/"+strconv.Itoa(id), raw, nil, 200).Success)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", id).Update("key", "private-fixture-rotated").Error)
	assert.False(t, post("bulk/review", session.AccessToken, review, 200).Success)
	versions[id] = listPending()
	assert.True(t, post("bulk/review", session.AccessToken, review, 200).Success)
	assert.False(t, post("bulk/review", session.AccessToken, review, 200).Success)
	ch, err := model.GetChannelById(id, false)
	require.NoError(t, err)
	assert.Equal(t, root.Id, ch.ReviewedBy)
	assert.Equal(t, "approved", ch.ReviewStatus)
	assert.Equal(t, common.ChannelStatusEnabled, ch.Status)
	var reviews []model.AuditLog
	require.NoError(t, model.LOG_DB.Where("action = ?", "channel.review").Find(&reviews).Error)
	require.Len(t, reviews, 1)
	assert.Equal(t, root.Id, reviews[0].UserId)
	assert.Equal(t, "session", reviews[0].AuthMethod)
}
