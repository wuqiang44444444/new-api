package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type bulkResponse struct {
	Success bool         `json:"success"`
	Error   string       `json:"error"`
	Results []bulkResult `json:"results"`
	Count   int          `json:"count"`
}

func bulkRequest(t *testing.T, handler gin.HandlerFunc, body any) bulkResponse {
	t.Helper()
	var out bulkResponse
	r := modelManagementRequest(t, handler, http.MethodPost, "/api/channel/bulk", body, &out)
	assert.NotContains(t, r.Body.String(), "private-fixture")
	return out
}

func TestChannelBulkDatabaseMatrix(t *testing.T) {
	for _, kind := range []string{"postgres", "sqlite", "mysql"} {
		t.Run(kind, func(t *testing.T) {
			dsn := os.Getenv(map[string]string{"postgres": "TEST_POSTGRES_DSN", "mysql": "TEST_MYSQL_DSN"}[kind])
			if kind != "sqlite" && dsn == "" {
				t.Skip("no isolated database configured")
			}
			var db *gorm.DB
			if kind == "sqlite" {
				db = setupAssetTenantControllerTestDB(t)
				require.NoError(t, db.AutoMigrate(&model.ChannelBulkReceipt{}, &model.SystemTask{}))
			} else {
				db = modelManagementDB(t, kind, dsn)
			}
			existing := model.Channel{Name: "before", Type: 1, Models: "old", Group: "default", Key: "private-fixture", Setting: common.GetPointer(`{"proxy":"http://example.invalid:8080","future":true,"http2_connection_shards":3}`), Weight: common.GetPointer(uint(8)), UsedQuota: 13}
			require.NoError(t, db.Create(&existing).Error)
			require.NoError(t, existing.AddAbilities(db))
			items := []gin.H{
				{
					"action": "create", "type": 3, "name": "azure", "other": "v1", "base_url": "https://example.invalid",
					"key": "private-fixture-2", "models": []string{"alpha", "beta"}, "azure_responses_version": "preview",
					"enabled": false, "priority": 12, "weight": 35, "responses_websocket_enabled": true,
					"response_usage_filters": []string{"usage.cost"}, "http_protocol": "http1",
				},
				{"action": "update", "id": existing.Id, "auto_ban": false, "weight": 0, "models": []string{"new"}, "tag": "team", "openai_organization": "example-org"},
			}
			req := gin.H{"items": items}
			var count int64
			require.NoError(t, db.Model(&existing).Update("used_quota", 25).Error)
			out := bulkRequest(t, ApplyChannelBulk, req)
			require.True(t, out.Success, out.Error)
			require.Len(t, out.Results, 2)
			added, err := model.GetChannelById(out.Results[0].ID, true)
			require.NoError(t, err)
			assert.Equal(t, "azure", added.Name)
			assert.Equal(t, 2, added.Status)
			assert.Equal(t, model.ChannelReviewPending, added.ReviewStatus)
			assert.Equal(t, model.ChannelReviewPending, out.Results[0].ReviewStatus)
			assert.Equal(t, "preview", added.GetOtherSettings().AzureResponsesVersion)
			assert.EqualValues(t, 12, added.GetPriority())
			assert.Equal(t, 35, added.GetWeight())
			assert.True(t, added.GetSetting().ResponsesWebSocketEnabled)
			assert.Equal(t, "http1", added.GetSetting().HTTPProtocol)
			assert.Equal(t, []string{"usage.cost"}, added.GetSetting().ResponseUsageFilters)
			current, err := model.GetChannelById(existing.Id, true)
			require.NoError(t, err)
			assert.Equal(t, existing.Key, current.Key)
			require.NotNil(t, current.OpenAIOrganization)
			assert.Equal(t, "example-org", *current.OpenAIOrganization)
			assert.EqualValues(t, 25, current.UsedQuota)
			assert.Equal(t, 0, current.GetWeight())
			assert.False(t, current.GetAutoBan())
			assert.JSONEq(t, *existing.Setting, *current.Setting)
			var abilities []model.Ability
			require.NoError(t, db.Where("channel_id = ?", existing.Id).Find(&abilities).Error)
			require.Len(t, abilities, 1)
			assert.Equal(t, "new", abilities[0].Model)
			assert.True(t, abilities[0].Enabled)
			status := gin.H{"items": []gin.H{{"id": added.Id, "action": "enable"}, {"id": existing.Id, "action": "disable"}}}
			blocked := bulkRequest(t, ApplyChannelBulk, status)
			require.False(t, blocked.Success)
			require.Len(t, blocked.Results, 2)
			assert.Equal(t, "review_required", blocked.Results[0].Error)
			require.NoError(t, model.AttachChannelReviewVersions([]*model.Channel{added}))
			versions := map[int]string{added.Id: added.ReviewVersion}
			require.Error(t, model.ApproveChannels([]int{added.Id, added.Id + 100}, versions, 7, model.ChannelStatusAudit{}))
			unchanged, err := model.GetChannelById(added.Id, false)
			require.NoError(t, err)
			assert.Equal(t, model.ChannelReviewPending, unchanged.ReviewStatus)
			assert.Equal(t, common.ChannelStatusManuallyDisabled, unchanged.Status)
			require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ? AND enabled = ?", added.Id, true).Count(&count).Error)
			assert.Zero(t, count)
			require.NoError(t, model.ApproveChannels([]int{added.Id}, versions, 7, model.ChannelStatusAudit{}))
			approved, err := model.GetChannelById(added.Id, false)
			require.NoError(t, err)
			assert.Equal(t, model.ChannelReviewApproved, approved.ReviewStatus)
			assert.Equal(t, 7, approved.ReviewedBy)
			assert.Positive(t, approved.ReviewedAt)
			assert.Equal(t, common.ChannelStatusEnabled, approved.Status)
			require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ? AND enabled = ? AND priority = ? AND weight = ?", added.Id, true, 12, 35).Count(&count).Error)
			assert.EqualValues(t, 2, count)
			require.Error(t, model.ApproveChannels([]int{added.Id}, versions, 8, model.ChannelStatusAudit{}))
			_, err = model.UpdateChannelStatusWithActor(added.Id, "", common.ChannelStatusManuallyDisabled, "manual", 7)
			require.NoError(t, err)
			require.True(t, bulkRequest(t, ApplyChannelBulk, status).Success)
			require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ? AND enabled = ?", added.Id, true).Count(&count).Error)
			assert.EqualValues(t, 2, count)
			require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ? AND enabled = ?", existing.Id, true).Count(&count).Error)
			assert.Zero(t, count)
			single := gin.H{"items": items[:1]}
			actor := 7
			submit := func(c *gin.Context) {
				c.Set("id", actor)
				c.Request.Header.Set("Idempotency-Key", "import-123")
				ApplyChannelBulk(c)
			}
			require.True(t, bulkRequest(t, submit, single).Success)
			retry := bulkRequest(t, submit, single)
			assert.False(t, retry.Success)
			assert.Equal(t, "commit", retry.Error)
			actor = 8
			require.True(t, bulkRequest(t, submit, single).Success)
			require.NoError(t, db.Model(&model.Channel{}).Count(&count).Error)
			assert.EqualValues(t, 4, count)
			require.NoError(t, db.Model(&existing).Update("name", "edited elsewhere").Error)
			changes := []model.ChannelBulkChange{
				{After: model.Channel{Type: 1, Name: "rollback", Models: "rollback", Group: "default", Key: "private-fixture"}},
				{Before: current, After: *current, Columns: []string{"weight"}},
			}
			require.ErrorIs(t, model.ApplyChannelBulk(changes, "rolled-back", common.GetTimestamp()+300, 1, model.ChannelStatusAudit{}), model.ErrStaleChannelBulk)
			for _, pair := range []struct {
				table any
				where string
			}{{&model.Channel{}, "name = 'rollback'"}, {&model.Ability{}, "model = 'rollback'"}, {&model.ChannelBulkReceipt{}, "digest = 'rolled-back'"}} {
				require.NoError(t, db.Model(pair.table).Where(pair.where).Count(&count).Error)
				assert.Zero(t, count)
			}
			ids := []int{existing.Id, added.Id}
			require.Equal(t, 2, bulkRequest(t, BatchSetChannelProxy, gin.H{"ids": ids, "proxy": "http://u:private-fixture@localhost:8080"}).Count)
			updated, err := model.GetChannelById(existing.Id, true)
			require.NoError(t, err)
			assert.JSONEq(t, `{"proxy":"http://u:private-fixture@localhost:8080","future":true,"http2_connection_shards":3}`, *updated.Setting)
			assert.Equal(t, "edited elsewhere", updated.Name)
			require.Equal(t, 2, bulkRequest(t, BatchSetChannelProxy, gin.H{"ids": ids, "clear": true}).Count)
			updated, err = model.GetChannelById(added.Id, true)
			require.NoError(t, err)
			assert.Empty(t, updated.GetSetting().Proxy)
		})
	}
}

func TestChannelBulkModelDiscoveryUsesStoredProxyAndNeverTests(t *testing.T) {
	db := setupAssetTenantControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.ChannelBulkReceipt{}, &model.SystemTask{}))
	var calls atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, "example.invalid", r.URL.Host)
		assert.Equal(t, "/v1/models", r.URL.Path)
		assert.Equal(t, "Bearer private-fixture-new", r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(`{"data":[{"id":"alpha"}]}`))
	}))
	defer proxy.Close()
	channel := model.Channel{Type: 1, Name: "request", Key: "private-fixture", Models: "old", BaseURL: common.GetPointer("http://old.invalid"), Setting: common.GetPointer(fmt.Sprintf(`{"proxy":%q}`, proxy.URL))}
	require.NoError(t, db.Create(&channel).Error)
	item := gin.H{"action": "update", "id": channel.Id, "model_source": "auto", "base_url": "http://example.invalid"}
	req := gin.H{"items": []gin.H{item}}
	missingKey := bulkRequest(t, ApplyChannelBulk, req)
	require.Len(t, missingKey.Results, 1)
	assert.Equal(t, "key", missingKey.Results[0].Error)
	item["key"] = "private-fixture-new"
	bad := bulkRequest(t, ApplyChannelBulk, gin.H{"items": []gin.H{item, {"action": "delete", "id": 5}}})
	require.False(t, bad.Success)
	assert.Zero(t, calls.Load())
	out := bulkRequest(t, ApplyChannelBulk, req)
	require.True(t, out.Success, out.Results)
	assert.Equal(t, int32(1), calls.Load())
	updated, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, "alpha", updated.Models)
	assert.Equal(t, item["key"], updated.Key)
	assert.Equal(t, item["base_url"], updated.GetBaseURL())
}

func TestChannelBulkCreateDiscoveryFailureLeavesBatchUnwritten(t *testing.T) {
	db := setupAssetTenantControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.SystemTask{}))
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/models", r.URL.Path)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer upstream.Close()
	out := bulkRequest(t, ApplyChannelBulk, gin.H{"items": []gin.H{
		{"action": "create", "type": 1, "name": "manual", "key": "private-fixture", "models": []string{"alpha"}},
		{"action": "create", "type": 1, "name": "auto", "key": "private-fixture", "model_source": "auto", "base_url": upstream.URL},
	}})
	require.False(t, out.Success)
	require.Len(t, out.Results, 2)
	assert.Empty(t, out.Results[0].Error)
	assert.Equal(t, "fetch", out.Results[1].Error)
	var count int64
	require.NoError(t, db.Model(&model.Channel{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestChannelBulkRejectsInvalidAndUnauthorizedOperations(t *testing.T) {
	db := setupAssetTenantControllerTestDB(t)
	channel := model.Channel{Name: "existing", Type: 1, Models: "alpha", Key: "private-fixture"}
	require.NoError(t, db.Create(&channel).Error)
	for field, value := range (gin.H{"status": 1, "used_quota": 22, "type": 3, "weight": -1, "model_mapping": gin.H{"a": "b", "b": "a"}, "key": "one\ntwo", "proxy": "http://example.invalid", "groups": []string{"unknown-123"}, "models": "alpha,beta", "setting": gin.H{"proxy": "test"}, "base_url": "https://other.invalid", "enabled": true, "model_source": "invalid"}) {
		item := gin.H{"action": "update", "id": channel.Id, field: value}
		assert.False(t, bulkRequest(t, ApplyChannelBulk, gin.H{"items": []gin.H{item}}).Success, field)
	}
	item := gin.H{"action": "update", "id": channel.Id, "name": "new"}
	duplicate := bulkRequest(t, ApplyChannelBulk, gin.H{"items": []gin.H{item, item}})
	require.Len(t, duplicate.Results, 2)
	assert.Equal(t, "duplicate", duplicate.Results[1].Error)
	obsolete := bulkRequest(t, ApplyChannelBulk, gin.H{"items": []gin.H{item}, "confirmation": gin.H{}})
	assert.Equal(t, "format", obsolete.Error)
	deny := func(c *gin.Context) {
		c.Set("use_access_token", true)
		c.Set("access_token_scopes", []string{})
		ApplyChannelBulk(c)
	}
	denied := bulkRequest(t, deny, gin.H{"items": []gin.H{item}})
	require.False(t, denied.Success)
	assert.Equal(t, "permission", denied.Results[0].Error)
	for _, body := range []gin.H{{"ids": []int{channel.Id}}, {"ids": []int{channel.Id}, "proxy": ""}, {"ids": []int{channel.Id}, "clear": true, "proxy": "http://test.invalid"}, {"ids": []int{channel.Id}, "proxy": "http://test.invalid/bad"}, {"ids": []int{channel.Id, 999}, "proxy": "http://test.invalid"}} {
		assert.False(t, bulkRequest(t, BatchSetChannelProxy, body).Success)
	}
	current, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Nil(t, current.Setting)
}

func TestChannelBulkIndependentKeys(t *testing.T) {
	db := setupAssetTenantControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.ChannelBulkReceipt{}, &model.SystemTask{}))
	items := make([]gin.H, 100)
	for i := range items {
		items[i] = gin.H{"action": "create", "type": 1, "key": fmt.Sprintf("private-fixture-%d", i), "name": fmt.Sprint(i), "model_source": "manual", "models": []string{"alpha"}}
	}
	req := gin.H{"items": items}
	out := bulkRequest(t, ApplyChannelBulk, req)
	require.True(t, out.Success, out.Error)
	require.Len(t, out.Results, 100)
	for i, row := range out.Results {
		current, err := model.GetChannelById(row.ID, true)
		require.NoError(t, err)
		assert.Equal(t, items[i]["key"], current.Key)
		assert.Equal(t, i, row.Index)
		assert.Equal(t, model.ChannelReviewPending, current.ReviewStatus)
		assert.Equal(t, common.ChannelStatusManuallyDisabled, current.Status)
	}
}

func TestChannelBulkReviewCannotBeBypassed(t *testing.T) {
	db := setupAssetTenantControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.ChannelBulkReceipt{}, &model.SystemTask{}))
	items := []gin.H{
		{"action": "create", "name": "first", "key": "private-fixture-1", "type": 1, "enabled": true, "tag": "imports", "models": []string{"alpha"}},
		{"action": "create", "name": "second", "key": "private-fixture-2", "type": 1, "models": []string{"beta"}},
	}
	req := gin.H{"items": items}
	out := bulkRequest(t, ApplyChannelBulk, req)
	require.True(t, out.Success)
	require.Len(t, out.Results, 2)
	id, second := out.Results[0].ID, out.Results[1].ID
	removed, err := model.DeleteDisabledChannel()
	require.NoError(t, err)
	assert.Zero(t, removed)
	manual := model.Channel{Type: 1, Key: "private-fixture-3", Name: "normal", Models: "normal", Group: "default", Status: common.ChannelStatusManuallyDisabled}
	require.NoError(t, manual.InsertWithActor(7))
	_, err = model.UpdateChannelStatusWithActor(id, "", 1, "manual", 7)
	require.Error(t, err)
	_, err = model.UpdateChannelStatusesWithActor([]int{manual.Id, id}, 1, "batch", 7)
	require.Error(t, err)
	require.Error(t, model.EnableChannelByTagWithActor("imports", 7))
	assert.False(t, model.UpdateChannelStatus(id, "", 1, "automatic"))
	require.Error(t, model.UpdateAbilityStatus(id, true))
	edit := model.Channel{Id: id, Name: "edited", ChannelReview: model.ChannelReview{ReviewStatus: model.ChannelReviewApproved}}
	require.NoError(t, edit.UpdateWithActor(7))
	current, err := model.GetChannelById(id, false)
	require.NoError(t, err)
	assert.Equal(t, model.ChannelReviewPending, current.ReviewStatus)
	assert.Equal(t, common.ChannelStatusManuallyDisabled, current.Status)
	var count int64
	require.NoError(t, db.Model(&model.Ability{}).Where("enabled = ?", true).Count(&count).Error)
	assert.Zero(t, count)
	var pending []*model.Channel
	require.NoError(t, db.Omit("key").Where("review_status = ?", model.ChannelReviewPending).Find(&pending).Error)
	require.Len(t, pending, 2)
	require.NoError(t, model.AttachChannelReviewVersions(pending))
	versions := map[int]string{}
	for _, ch := range pending {
		versions[ch.Id] = ch.ReviewVersion
	}
	for _, ids := range [][]int{{id, id}, {id, manual.Id}, {0}, {}} {
		require.Error(t, model.ApproveChannels(ids, versions, 7, model.ChannelStatusAudit{}))
	}
	require.NoError(t, model.ApproveChannels([]int{second, id}, versions, 7, model.ChannelStatusAudit{}))
	require.NoError(t, db.Model(&model.Channel{}).Where("review_status = ? AND status = ? AND reviewed_by = ?", model.ChannelReviewApproved, common.ChannelStatusEnabled, 7).Count(&count).Error)
	assert.EqualValues(t, 2, count)
	changed, err := model.UpdateChannelStatusWithActor(manual.Id, "", 1, "manual", 7)
	require.NoError(t, err)
	assert.True(t, changed)
}
