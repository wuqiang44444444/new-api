package controller

import (
	"bytes"
	"context"
	"fmt"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSeedanceSaveDefaultGroupAndReceipt(t *testing.T) {
	for _, kind := range []string{"existing_id", "existing_without_id", "unrecognized_conflict", "conflicting_ids"} {
		t.Run(kind, func(t *testing.T) {
			hasID := kind == "existing_id"
			db := setupAssetTenantControllerTestDB(t)
			version := seedPublishedSeedanceControllerArtifact(t)
			require.NoError(t, db.Create(&model.User{Id: 901, Username: "admin", Role: common.RoleRootUser, Status: common.UserStatusEnabled, Group: "default"}).Error)
			service.InitHttpClient()
			var requests atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				assert.Equal(t, "/v1/asset/CreateAssetGroup", r.URL.Path)
				assert.Equal(t, "tdapi", r.URL.Query().Get("provider"))
				var body struct{ Name string }
				assert.NoError(t, common.DecodeJson(r.Body, &body))
				assert.Equal(t, "aigctokenaigeneraltokenai", body.Name)
				w.WriteHeader(409)
				switch kind {
				case "existing_id":
					fmt.Fprint(w, `{"ResponseMetadata":{"Error":{"Code":"AssetGroupAlreadyExists"}},"Result":{"Id":"existing"}}`)
				case "existing_without_id":
					fmt.Fprint(w, `{"ResponseMetadata":{"Error":{"Code":"AssetGroupAlreadyExists"}}}`)
				case "conflicting_ids":
					fmt.Fprint(w, `{"ResponseMetadata":{"Error":{"Code":"AssetGroupAlreadyExists"}},"Result":{"Id":"first","GroupId":"second"}}`)
				default:
					fmt.Fprint(w, `{"error":"unknown conflict"}`)
				}
			}))
			defer upstream.Close()
			channel := model.Channel{Type: constant.ChannelTypeSeedanceLink, Name: "test", Models: "alias", Group: "default", BaseURL: &upstream.URL, Key: "fixture", SeedancePluginVersion: version, ModelMapping: common.GetPointer(`{"alias":"sdan-2.5-tdapi"}`)}
			channel.SetOtherSettings(dto.ChannelOtherSettings{VideoUpstreamProtocol: dto.VideoUpstreamProtocolJDCloudModelArkV3, AssetUpstreamProtocol: dto.AssetUpstreamProtocolNone, AssetMinURLTTLSeconds: 3600, AssetProvider: "tdapi"})
			call := func(key string, limited bool) bool {
				raw, err := common.Marshal(AddChannelRequest{Mode: "single", Channel: &channel})
				require.NoError(t, err)
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Set("role", common.RoleRootUser)
				c.Set("username", "admin")
				c.Set("id", 901)
				c.Set("use_access_token", limited)
				c.Request = httptest.NewRequest("POST", "/api/channel/", bytes.NewReader(raw))
				c.Request.Header.Set("Content-Type", "application/json")
				c.Request.Header.Set("Idempotency-Key", key)
				AddChannel(c)
				var result struct {
					Success bool
					Message string
				}
				require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &result))
				if !limited && hasID {
					require.True(t, result.Success, result.Message)
				}
				return result.Success
			}
			require.False(t, call("denied", true))
			assert.Zero(t, requests.Load())
			assert.Equal(t, hasID, call("save", false))
			assert.Equal(t, hasID, call("save", false))
			if !hasID {
				require.False(t, call("retry", false))
			}
			assert.EqualValues(t, 1, requests.Load())
			var channels []model.Channel
			require.NoError(t, db.Find(&channels).Error)
			if !hasID {
				require.Empty(t, channels)
				return
			}
			require.Len(t, channels, 1)
			group, err := channels[0].DefaultAssetGroup(t.Context())
			require.NoError(t, err)
			require.NotNil(t, group)
			assert.Equal(t, "existing", group.ProviderGroupID)
		})
	}
}

func TestSeedanceCompatibleFrozenTask(t *testing.T) {
	fx := seedanceDraftFixture(t, dto.VideoUpstreamProtocolModelArkV3Compatible, "vendor-model")
	var result struct{ ID string }
	body := fx.submitCreate()
	require.NoError(t, common.UnmarshalJsonStr(body, &result))
	require.NotEmpty(t, result.ID)
	task := fx.loadTask(result.ID)
	assert.Equal(t, dto.VideoUpstreamProtocolModelArkV3Compatible, task.PrivateData.VideoUpstreamProtocol)
	assert.Contains(t, string(fx.createRequestBody()), `"model":"vendor-model"`)
	fx.queryStatus.Store(int32(404))
	fx.pollOnce(result.ID)
	assert.NotEqual(t, model.TaskStatus(model.TaskStatusFailure), fx.loadTask(result.ID).Status)
	fx.queryStatus.Store(int32(200))
	originalHold := fx.userQuota()
	for _, status := range []string{"cancelled", "expired"} {
		fx.queryBodyRes.Store(fmt.Sprintf(`{"id":"prov-task-1","status":%q}`, status))
		for i := 0; i < 4; i++ {
			fx.pollOnce(result.ID)
		}
		assert.Equal(t, model.TaskStatus(model.TaskStatusReconciliationRequired), fx.loadTask(result.ID).Status)
		assert.Equal(t, originalHold, fx.userQuota())
	}
	fx.queryBodyRes.Store(`{"id":"prov-task-1","status":"succeeded","usage":{"completion_tokens":10}}`)
	fx.pollOnce(result.ID)
	assert.NotEqual(t, model.TaskStatus(model.TaskStatusSuccess), fx.loadTask(result.ID).Status)
	fx.queryBodyRes.Store(seedanceDraftResult("prov-task-1", "4K", `,"seed":0,"priority":0`, 10))
	fx.pollOnce(result.ID)
	done := fx.loadTask(result.ID)
	assert.Equal(t, model.TaskStatus(model.TaskStatusSuccess), done.Status)
	view := done.ToModelArkVideoTask()
	assert.Equal(t, "4K", view.Resolution)
	require.NotNil(t, view.Seed)
	assert.Zero(t, *view.Seed)
	require.NotNil(t, view.Priority)
	assert.Zero(t, *view.Priority)
	assert.EqualValues(t, 1, fx.createCalls.Load())
}

func TestSeedanceCompatibleAmbiguousCreation(t *testing.T) {
	for _, status := range []int32{200, 401} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			fx := seedanceDraftFixture(t, dto.VideoUpstreamProtocolModelArkV3Compatible, "vendor-model")
			fx.createStatus.Store(status)
			fx.createBodyRes.Store(`{"id":"unexpected","error":{"code":"AuthenticationError"}}`)
			fx.submitCreate()
			var attempt model.TaskCreateAttempt
			require.NoError(t, fx.db.First(&attempt).Error)
			assert.Equal(t, model.TaskCreateAttemptUnknown, attempt.Status)
			assert.Equal(t, model.TaskCreateAttemptBillingHeld, attempt.BillingHoldState)
			assert.EqualValues(t, 1, fx.createCalls.Load())
		})
	}
}

func seedanceSaveTestRequest(t *testing.T, method, path string, body any, key, revision string, handler gin.HandlerFunc) (int, bool) {
	t.Helper()
	raw, err := common.Marshal(body)
	require.NoError(t, err)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Set("id", 901)
	c.Set("role", common.RoleRootUser)
	c.Set("username", "seedance-saver")
	c.Request = httptest.NewRequest(method, path, bytes.NewReader(raw))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request.Header.Set("Idempotency-Key", key)
	c.Request.Header.Set("If-Match", revision)
	handler(c)
	var result struct {
		Success bool
		Message string
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &result))
	if !result.Success {
		t.Logf("management response %d: %s", w.Code, result.Message)
	}
	return w.Code, result.Success
}

func TestSeedanceBatchPreflightBeforeDefaultGroupWrites(t *testing.T) {
	db := setupAssetTenantControllerTestDB(t)
	seedPublishedSeedanceControllerArtifact(t)
	var posts atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posts.Add(1)
		fmt.Fprint(w, `{"Result":{"Id":"unexpected"}}`)
	}))
	defer upstream.Close()
	ids := []int{}
	for _, project := range []string{"first", "second"} {
		ch := model.Channel{Type: constant.ChannelTypeSeedanceLink, Name: project, Models: "alias", Status: common.ChannelStatusManuallyDisabled, Tag: common.GetPointer("both"), BaseURL: &upstream.URL, Key: "fixture", Group: "default", ModelMapping: common.GetPointer(`{"alias":"sdan-2.5-tdapi"}`)}
		ch.SetOtherSettings(dto.ChannelOtherSettings{VideoUpstreamProtocol: dto.VideoUpstreamProtocolJDCloudModelArkV3, AssetUpstreamProtocol: dto.AssetUpstreamProtocolNone, AssetProvider: "tdapi", AssetMinURLTTLSeconds: 3600, AssetProviderProject: project})
		require.NoError(t, db.Create(&ch).Error)
		ids = append(ids, ch.Id)
	}
	_, ok := seedanceSaveTestRequest(t, "POST", "/api/channel/status/batch", ChannelStatusBatchRequest{Ids: ids, Status: common.ChannelStatusEnabled}, "", "", BatchUpdateChannelStatus)
	assert.False(t, ok)
	_, ok = seedanceSaveTestRequest(t, "POST", "/api/channel/tag/enabled", ChannelTag{Tag: "both"}, "", "", EnableTagChannels)
	assert.False(t, ok)
	assert.Zero(t, posts.Load())
	var disabled int64
	require.NoError(t, db.Model(&model.Channel{}).Where("status = ?", common.ChannelStatusManuallyDisabled).Count(&disabled).Error)
	assert.EqualValues(t, 2, disabled)
}

func TestSeedanceSaveReceiptBindsPatchAndReadRevision(t *testing.T) {
	db := setupAssetTenantControllerTestDB(t)
	version := seedPublishedSeedanceControllerArtifact(t)
	ch := model.Channel{Type: constant.ChannelTypeSeedanceLink, Name: "original", Models: "alias", Status: common.ChannelStatusManuallyDisabled, BaseURL: common.GetPointer("https://example.org"), Group: "default", Key: "fixture", ModelMapping: common.GetPointer(`{"alias":"doubao-seedance-2-0-fast-260128"}`)}
	ch.SetOtherSettings(dto.ChannelOtherSettings{VideoUpstreamProtocol: dto.VideoUpstreamProtocolModelArkV3Volcengine, AssetUpstreamProtocol: dto.AssetUpstreamProtocolNone})
	require.NoError(t, db.Create(&ch).Error)
	detailRecorder := httptest.NewRecorder()
	detail, _ := gin.CreateTestContext(detailRecorder)
	detail.Request = httptest.NewRequest("GET", fmt.Sprintf("/api/channel/%d", ch.Id), nil)
	detail.Params = gin.Params{{Key: "id", Value: fmt.Sprint(ch.Id)}}
	detail.Set("role", common.RoleRootUser)
	GetChannel(detail)
	var projected struct {
		Data struct {
			Revision string `json:"seedance_revision"`
			Key      string
		}
	}
	require.NoError(t, common.Unmarshal(detailRecorder.Body.Bytes(), &projected))
	require.NotEmpty(t, projected.Data.Revision)
	assert.Empty(t, projected.Data.Key)
	revision := projected.Data.Revision
	submit := func(key, rev, remark string) (int, bool) {
		return seedanceSaveTestRequest(t, "PUT", "/api/channel/", map[string]any{"id": ch.Id, "seedance_plugin_version": version, "remark": remark}, key, rev, UpdateChannel)
	}
	_, ok := submit("save", revision, "first")
	require.True(t, ok)
	_, ok = submit("save", revision, "first")
	require.True(t, ok)
	code, ok := submit("save", revision, "second")
	assert.False(t, ok)
	assert.Equal(t, 409, code)
	code, ok = submit("other-save", revision, "second")
	assert.False(t, ok)
	assert.Equal(t, 409, code)
	current, err := model.GetChannelById(ch.Id, true)
	require.NoError(t, err)
	require.NotNil(t, current.Remark)
	assert.Equal(t, "first", *current.Remark)
	_, ok = submit("other-save", current.SeedanceSaveRevision(), "second")
	require.True(t, ok)
}

func TestSeedanceConcurrentChannelSavesSearchOneTarget(t *testing.T) {
	db, dialect := openTaskDialectDatabase(t, &model.Channel{}, &model.Ability{}, &model.ChannelAssetCredential{}, &model.ChannelAssetScopeIdentity{}, &model.ChannelDefaultAssetGroup{}, &model.SeedanceGroupDispatch{}, &model.SeedanceSaveReceipt{}, &model.User{}, &model.Log{}, &model.AuditLog{}, &model.SystemTask{}, &model.TaskPlugin{})
	previous, oldLog := model.DB, model.LOG_DB
	oldMain, oldLogType := common.MainDatabaseType(), common.LogDatabaseType()
	oldMemory, oldRedis := common.MemoryCacheEnabled, common.RedisEnabled
	model.DB, model.LOG_DB = db, db
	common.SetDatabaseTypes(dialect, dialect)
	common.MemoryCacheEnabled, common.RedisEnabled = false, false
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previous, oldLog
		common.SetDatabaseTypes(oldMain, oldLogType)
		common.MemoryCacheEnabled, common.RedisEnabled = oldMemory, oldRedis
	})
	version := seedPublishedSeedanceControllerArtifact(t)
	var queries, posts atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	var exists atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("Action") {
		case "ListAssetGroups":
			queries.Add(1)
			if exists.Load() {
				fmt.Fprint(w, `{"Result":{"Items":[{"Id":"shared","Name":"aigctokenaigeneraltokenai","GroupType":"AIGC"}],"TotalCount":1}}`)
			} else {
				fmt.Fprint(w, `{"Result":{"Items":[],"TotalCount":0}}`)
			}
		case "CreateAssetGroup":
			if posts.Add(1) == 1 {
				close(entered)
			}
			<-release
			exists.Store(true)
			fmt.Fprint(w, `{"Result":{"Id":"shared"}}`)
		default:
			t.Errorf("unexpected management action")
		}
	}))
	defer upstream.Close()
	request := func(alias string) AddChannelRequest {
		ch := model.Channel{Type: constant.ChannelTypeSeedanceLink, Name: alias, Models: alias, Group: "default", BaseURL: &upstream.URL, Key: "fixture", SeedancePluginVersion: version, ModelMapping: common.GetPointer(fmt.Sprintf(`{%q:"doubao-seedance-2-0-mini-260615"}`, alias))}
		ch.SetOtherSettings(dto.ChannelOtherSettings{VideoUpstreamProtocol: dto.VideoUpstreamProtocolNexhinaModelArkV3, AssetUpstreamProtocol: dto.AssetUpstreamProtocolNexhinaArkV1, AssetMinURLTTLSeconds: 3600})
		return AddChannelRequest{Mode: "single", Channel: &ch}
	}
	call := func(alias string) (int, bool) {
		return seedanceSaveTestRequest(t, "POST", "/api/channel/", request(alias), alias, "", AddChannel)
	}
	done := make(chan bool, 1)
	go func() { _, ok := call("first"); done <- ok }()
	select {
	case <-entered:
	case <-done:
		close(release)
		t.Fatal("first save did not create a group")
	case <-time.After(10 * time.Second):
		close(release)
		t.Fatal("first save did not reach provider")
	}
	if dialect == common.DatabaseTypeSQLite {
		code, ok := call("second")
		close(release)
		require.True(t, <-done)
		assert.False(t, ok)
		assert.Equal(t, 409, code)
	} else {
		connData, err := common.Marshal(request("second"))
		require.NoError(t, err)
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSeedanceConcurrentSaveWorker$")
		cmd.Env = append(os.Environ(), "YG_SEEDANCE_WORKER_PREFIX="+db.NamingStrategy.(schema.NamingStrategy).TablePrefix)
		cmd.Stdin = bytes.NewReader(connData)
		output, err := cmd.CombinedOutput()
		close(release)
		require.True(t, <-done)
		require.NoError(t, err, string(output))
	}
	assert.EqualValues(t, 1, queries.Load())
	_, ok := call("second")
	require.True(t, ok)
	assert.EqualValues(t, 1, posts.Load())
	assert.EqualValues(t, 2, queries.Load())
	var groups []model.ChannelDefaultAssetGroup
	require.NoError(t, db.Find(&groups).Error)
	require.Len(t, groups, 2)
	assert.Equal(t, "shared", groups[0].ProviderGroupID)
	assert.Equal(t, "shared", groups[1].ProviderGroupID)
}

func TestSeedanceAssetDeleteHidesIndexBeforeProvider(t *testing.T) {
	fx := seedanceDraftFixture(t, dto.VideoUpstreamProtocolNexhinaModelArkV3, "doubao-seedance-2-0-mini-260615")
	require.NoError(t, fx.db.AutoMigrate(&model.AssetCreationRecord{}, &model.ChannelDefaultAssetGroup{}, &model.ChannelAssetScopeIdentity{}))
	var ch model.Channel
	require.NoError(t, fx.db.First(&ch, fx.channelID).Error)
	require.NoError(t, fx.db.Create(&model.ChannelAssetScopeIdentity{ChannelID: ch.Id, Identity: "fixture"}).Error)
	var deletes atomic.Int32
	var countAtProvider int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "DeleteAsset", r.URL.Query().Get("Action"))
		deletes.Add(1)
		assert.NoError(t, fx.db.Model(&model.AssetCreationRecord{}).Where("removed = ?", false).Count(&countAtProvider).Error)
		fmt.Fprint(w, `{"Result":{}}`)
	}))
	defer upstream.Close()
	ch.BaseURL = &upstream.URL
	ch.SetOtherSettings(dto.ChannelOtherSettings{VideoUpstreamProtocol: dto.VideoUpstreamProtocolNexhinaModelArkV3, AssetUpstreamProtocol: dto.AssetUpstreamProtocolNexhinaArkV1, AssetMinURLTTLSeconds: 3600})
	require.NoError(t, fx.db.Save(&ch).Error)
	scope, err := model.ChannelAssetReuseScope(ch.Id)
	require.NoError(t, err)
	caller := model.AssetListScope{User: fx.userID, App: 95, Kind: "asset", Domain: scope}
	ctx := t.Context()
	require.NoError(t, fx.db.Migrator().DropTable(&model.AssetCreationRecord{}))
	require.ErrorIs(t, service.DeleteRemoteAsset(service.WithAssetCaller(ctx, 95), "default", fx.userID, "customer-video", "id"), service.ErrAssetLibraryUnavailable)
	assert.Zero(t, deletes.Load())
	require.NoError(t, fx.db.AutoMigrate(&model.AssetCreationRecord{}))
	require.NoError(t, caller.Observe(ctx, "", model.AssetListItem{ID: "id", Status: "ready"}, false))
	require.NoError(t, service.DeleteRemoteAsset(service.WithAssetCaller(ctx, 95), "default", fx.userID, "customer-video", "id"))
	assert.EqualValues(t, 1, deletes.Load())
	assert.Zero(t, countAtProvider)
	page, err := service.ListAssetRecords(ctx, "default", fx.userID, 95, "customer-video", "asset", "", 10)
	require.NoError(t, err)
	assert.Empty(t, page.Data)
}

func TestSeedanceViduSaveSkipsDefaultGroup(t *testing.T) {
	db := setupAssetTenantControllerTestDB(t)
	version := seedPublishedSeedanceControllerArtifact(t)
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests.Add(1) }))
	defer upstream.Close()
	ch := model.Channel{Type: constant.ChannelTypeSeedanceLink, Name: "vidu", Models: "alias", Group: "default", Key: "fixture", BaseURL: &upstream.URL, SeedancePluginVersion: version, ModelMapping: common.GetPointer(`{"alias":"viduq3.1-drama-std"}`)}
	ch.SetOtherSettings(dto.ChannelOtherSettings{VideoUpstreamProtocol: dto.VideoUpstreamProtocolViduModelArkV3, AssetUpstreamProtocol: dto.AssetUpstreamProtocolNone})
	_, ok := seedanceSaveTestRequest(t, "POST", "/api/channel/", AddChannelRequest{Mode: "single", Channel: &ch}, "vidu", "", AddChannel)
	require.True(t, ok)
	var channels, groups int64
	require.NoError(t, db.Model(&model.Channel{}).Count(&channels).Error)
	require.NoError(t, db.Model(&model.ChannelDefaultAssetGroup{}).Count(&groups).Error)
	assert.EqualValues(t, 1, channels)
	assert.Zero(t, groups)
	assert.Zero(t, requests.Load())
}

func TestSeedanceEditFailurePreservesTenantAndBinding(t *testing.T) {
	db := setupAssetTenantControllerTestDB(t)
	version := seedPublishedSeedanceControllerArtifact(t)
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusConflict)
		fmt.Fprint(w, `{"ResponseMetadata":{"Error":{"Code":"AssetGroupAlreadyExists"}}}`)
	}))
	defer upstream.Close()
	origin := model.Channel{Type: constant.ChannelTypeSeedanceLink, Name: "old", Models: "alias", Status: common.ChannelStatusManuallyDisabled, Group: "default", Key: "fixture", BaseURL: &upstream.URL, SeedancePluginVersion: version, ModelMapping: common.GetPointer(`{"alias":"sdan-2.5-tdapi"}`)}
	settings := dto.ChannelOtherSettings{VideoUpstreamProtocol: dto.VideoUpstreamProtocolJDCloudModelArkV3, AssetUpstreamProtocol: dto.AssetUpstreamProtocolJDCloud, AssetProvider: "tdapi", AssetProviderProject: "old", AssetMinURLTTLSeconds: 3600}
	origin.SetOtherSettings(settings)
	require.NoError(t, origin.InsertWithActor(901))
	require.NoError(t, db.Create(&model.ChannelDefaultAssetGroup{ChannelID: origin.Id, ProviderGroupID: "before"}).Error)
	scope, err := model.ChannelAssetReuseScope(origin.Id)
	require.NoError(t, err)
	candidate := origin
	settings.AssetProviderProject = "new"
	candidate.SetOtherSettings(settings)
	code, ok := seedanceSaveTestRequest(t, "PUT", "/api/channel/", map[string]any{"id": origin.Id, "seedance_plugin_version": version, "settings": candidate.OtherSettings, "key": "replacement", "name": "new", "confirm_asset_tenant_replacement": true}, "change", "", UpdateChannel)
	assert.False(t, ok)
	assert.Equal(t, 409, code)
	assert.EqualValues(t, 1, calls.Load())
	saved, err := model.GetChannelById(origin.Id, true)
	require.NoError(t, err)
	assert.Equal(t, origin.SeedanceSaveRevision(), saved.SeedanceSaveRevision())
	savedScope, err := model.ChannelAssetReuseScope(origin.Id)
	require.NoError(t, err)
	assert.Equal(t, scope, savedScope)
	binding, err := saved.DefaultAssetGroup(t.Context())
	require.NoError(t, err)
	require.NotNil(t, binding)
	assert.Equal(t, "before", binding.ProviderGroupID)
}

func TestSeedanceConcurrentSaveWorker(t *testing.T) {
	prefix := os.Getenv("YG_SEEDANCE_WORKER_PREFIX")
	if prefix == "" {
		t.Skip("only runs as an isolated management test worker")
	}
	var driver gorm.Dialector
	dialect := common.DatabaseType(os.Getenv("TEST_TASK_DB_DIALECT"))
	switch dialect {
	case common.DatabaseTypeMySQL:
		driver = mysql.Open(os.Getenv("TEST_MYSQL_DSN"))
	case common.DatabaseTypePostgreSQL:
		driver = postgres.Open(os.Getenv("TEST_POSTGRES_DSN"))
	default:
		t.Fatal("test worker requires a disposable server database")
	}
	db, err := gorm.Open(driver, &gorm.Config{NamingStrategy: schema.NamingStrategy{TablePrefix: prefix}})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	defer sqlDB.Close()
	model.DB, model.LOG_DB = db, db
	common.SetDatabaseTypes(dialect, dialect)
	common.RedisEnabled, common.MemoryCacheEnabled = false, false
	var req AddChannelRequest
	require.NoError(t, common.DecodeJson(os.Stdin, &req))
	code, ok := seedanceSaveTestRequest(t, "POST", "/api/channel/", req, "second", "", AddChannel)
	assert.False(t, ok)
	assert.Equal(t, 409, code)
}

func TestSeedanceEnablePreparesBindingAtomically(t *testing.T) {
	for _, providerSuccess := range []bool{true, false} {
		t.Run(fmt.Sprint(providerSuccess), func(t *testing.T) {
			setupAssetTenantControllerTestDB(t)
			seedPublishedSeedanceControllerArtifact(t)
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				assert.Equal(t, "/v1/asset/CreateAssetGroup", r.URL.Path)
				if providerSuccess {
					fmt.Fprint(w, `{"Result":{"Id":"prepared"}}`)
				} else {
					w.WriteHeader(409)
					fmt.Fprint(w, `{"ResponseMetadata":{"Error":{"Code":"AssetGroupAlreadyExists"}}}`)
				}
			}))
			defer upstream.Close()
			ch := model.Channel{Type: constant.ChannelTypeSeedanceLink, Status: common.ChannelStatusManuallyDisabled, Name: "to-enable", Models: "alias", Group: "default", Key: "fixture", BaseURL: &upstream.URL, ModelMapping: common.GetPointer(`{"alias":"sdan-2.5-tdapi"}`)}
			ch.SetOtherSettings(dto.ChannelOtherSettings{VideoUpstreamProtocol: dto.VideoUpstreamProtocolJDCloudModelArkV3, AssetUpstreamProtocol: dto.AssetUpstreamProtocolNone, AssetProvider: "tdapi", AssetMinURLTTLSeconds: 3600})
			require.NoError(t, ch.Insert())
			code, ok := seedanceSaveTestRequest(t, "POST", fmt.Sprintf("/api/channel/%d/status", ch.Id), ChannelStatusRequest{Status: common.ChannelStatusEnabled}, "enable", "", func(c *gin.Context) {
				c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(ch.Id)}}
				UpdateChannelStatus(c)
			})
			assert.Equal(t, providerSuccess, ok)
			saved, err := model.GetChannelById(ch.Id, true)
			require.NoError(t, err)
			group, err := saved.DefaultAssetGroup(t.Context())
			require.NoError(t, err)
			if providerSuccess {
				assert.Equal(t, 200, code)
				assert.Equal(t, common.ChannelStatusEnabled, saved.Status)
				require.NotNil(t, group)
				assert.Equal(t, "prepared", group.ProviderGroupID)
			} else {
				assert.Equal(t, 409, code)
				assert.Equal(t, common.ChannelStatusManuallyDisabled, saved.Status)
				assert.Nil(t, group)
			}
			assert.EqualValues(t, 1, calls.Load())
		})
	}
}
