package controller

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/pkg/minimaxplugin"
	"github.com/QuantumNous/new-api/pkg/seedanceplugin"
	"github.com/QuantumNous/new-api/plugins"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestLinkPluginPublicationAndFrozenReads(t *testing.T) {
	db, dialect := openTaskDialectDatabase(t, &model.TaskPlugin{}, &model.Channel{})
	oldDB, mainType, logType := model.DB, common.MainDatabaseType(), common.LogDatabaseType()
	oldSeedance, oldMiniMax := seedanceplugin.Default, minimaxplugin.Default
	oldErrors := taskPluginSyncState.errors
	model.DB = db
	common.SetDatabaseTypes(dialect, dialect)
	seedanceplugin.Default, minimaxplugin.Default = seedanceplugin.NewStore(), minimaxplugin.NewStore()
	taskPluginSyncState.errors = map[string]string{}
	t.Cleanup(func() {
		model.DB = oldDB
		common.SetDatabaseTypes(mainType, logType)
		seedanceplugin.Default, minimaxplugin.Default = oldSeedance, oldMiniMax
		taskPluginSyncState.errors = oldErrors
	})

	ctx := t.Context()
	require.NoError(t, seedanceplugin.Default.EnsureSeeded(ctx))
	require.NoError(t, minimaxplugin.Default.EnsureSeeded(ctx))
	require.NoError(t, db.Model(&model.TaskPlugin{}).Where(&model.TaskPlugin{Active: true}).
		Updates(map[string]any{"enabled": true, "icon": "fixture-icon"}).Error)

	// Count actual payloads delivered to the application, independent of SQL dialect.
	payload := 0
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:plugin_payload", func(tx *gorm.DB) {
		if row, ok := tx.Statement.Dest.(*model.TaskPlugin); ok {
			payload += len(row.Source) + len(row.Icon)
		}
	}))
	cancelled, cancel := context.WithCancel(ctx)
	cancel() // disconnecting the admin must not cancel global publication
	syncSeedanceExtensionPlugins(cancelled, nil)
	syncMinimaxExtensionPlugins(cancelled, nil)
	require.Empty(t, taskPluginSyncState.errors)
	require.Equal(t, len(plugins.SeedanceSource())+len(plugins.MinimaxSource()), payload)
	payload = 0
	for range 2 {
		syncSeedanceExtensionPlugins(cancelled, nil)
		syncMinimaxExtensionPlugins(cancelled, nil)
		require.Empty(t, taskPluginSyncState.errors)
		_, err := seedanceplugin.Default.ResolveVersion(ctx, plugins.SeedanceVersion())
		require.NoError(t, err)
		_, err = minimaxplugin.Default.ResolveVersion(ctx, plugins.MinimaxVersion(), "jdcloud_video_task_v1")
		require.NoError(t, err)
	}
	assert.Zero(t, payload)
	_, err := seedanceplugin.Default.ResolveVersion(ctx, "")
	assert.ErrorIs(t, err, seedanceplugin.ErrVersionUnavailable)
	_, err = minimaxplugin.Default.ResolveVersion(ctx, plugins.MinimaxVersion(), "unknown")
	assert.ErrorIs(t, err, minimaxplugin.ErrVersionUnavailable)

	// The administrator disables the newly selected version between the
	// metadata and cold source reads. Only historical resolution may load it.
	stale := model.TaskPlugin{Key: jsplugin.SeedancePluginKey, Version: "1.0.1", APIVersion: 1,
		Source: deploymentOldSource, Active: true, Enabled: true}
	active, err := model.GetLinkPluginMetadata(jsplugin.SeedancePluginKey, "")
	require.NoError(t, err)
	require.NoError(t, db.Model(&model.TaskPlugin{}).Where("id = ?", active.Id).Update("active", false).Error)
	require.NoError(t, db.Create(&stale).Error)
	selected, err := model.GetLinkPluginMetadata(stale.Key, "")
	require.NoError(t, err)
	require.NoError(t, db.Model(&stale).Update("enabled", false).Error)
	require.NoError(t, seedanceplugin.Default.SyncSnapshot(ctx, []model.TaskPlugin{*selected}))
	version, issues := seedanceplugin.Default.Describe()
	assert.Empty(t, version)
	assert.NotEmpty(t, issues)
	require.NoError(t, db.Model(&stale).Update("active", false).Error)
	require.NoError(t, db.Model(active).Update("active", true).Error)
	historical, err := seedanceplugin.Default.ResolveVersion(ctx, stale.Version)
	require.NoError(t, err)
	assert.Equal(t, stale.Version, historical.Meta.Version)
	payload = 0
	syncSeedanceExtensionPlugins(ctx, nil)
	version, issues = seedanceplugin.Default.Describe()
	assert.Equal(t, active.Version, version)
	assert.Empty(t, issues)

	require.NoError(t, db.Model(active).Update("enabled", false).Error)
	syncSeedanceExtensionPlugins(ctx, nil)
	version, _ = seedanceplugin.Default.Describe()
	assert.Empty(t, version)
	_, err = seedanceplugin.Default.ResolveVersion(ctx, active.Version)
	require.NoError(t, err)
	assert.Zero(t, payload)
	require.NoError(t, db.Delete(active).Error)
	_, err = seedanceplugin.Default.ResolveVersion(ctx, active.Version)
	assert.ErrorIs(t, err, seedanceplugin.ErrVersionUnavailable)

	mm, err := model.GetLinkPluginMetadata(jsplugin.MinimaxPluginKey, "")
	require.NoError(t, err)
	digest := mm.SourceHash
	require.NoError(t, db.Model(mm).Update("source_hash", strings.Repeat("0", 64)).Error)
	syncMinimaxExtensionPlugins(ctx, nil)
	assert.NotEmpty(t, taskPluginSyncState.errors[mm.Key])
	_, err = minimaxplugin.Default.ActiveEntryFor("jdcloud_video_task_v1")
	require.ErrorIs(t, err, minimaxplugin.ErrUnavailable)
	require.NoError(t, db.Model(mm).Update("source_hash", digest).Error)
	syncMinimaxExtensionPlugins(ctx, nil)
	assert.Empty(t, taskPluginSyncState.errors[mm.Key])
	_, err = minimaxplugin.Default.ActiveEntryFor("jdcloud_video_task_v1")
	require.NoError(t, err)

	// A legacy row must be read again, but an unchanged artifact must not
	// replace the published engine and invalidate pricing on every sync.
	payload = 0
	require.NoError(t, db.Model(mm).Update("source_hash", "").Error)
	before, err := minimaxplugin.Default.ActiveEntryFor("jdcloud_video_task_v1")
	require.NoError(t, err)
	for range 2 {
		syncMinimaxExtensionPlugins(ctx, nil)
		active, err := minimaxplugin.Default.ActiveEntryFor("jdcloud_video_task_v1")
		require.NoError(t, err)
		assert.Same(t, before.Plugin, active.Plugin)
		frozen, err := minimaxplugin.Default.ResolveVersion(ctx, mm.Version, "jdcloud_video_task_v1")
		require.NoError(t, err)
		assert.Same(t, before.Plugin, frozen)
	}
	assert.Equal(t, 4*len(plugins.MinimaxSource()), payload)
}

func newPendingLinkTask(t *testing.T, key string) (*seedanceFundsFixture, string, int) {
	t.Helper()
	fx := newSeedanceFundsFixtureOnDatabase(t, openTaskDialectDatabase, &model.ErrorEvent{}, &model.Option{}, &model.TaskVideoResultObject{})
	var id string
	hold := seedanceFundsHold
	if key == jsplugin.SeedancePluginKey {
		id = decodeSeedanceFundsCreateID(t, fx.submitCreate())
		fx.queryBodyRes.Store(`{"id":"prov-task-1","status":"failed","error":{"code":"E01","message":"rejected"}}`)
	} else {
		hold = minimaxFundsHold
		configureMiniMaxFundsFixture(t, fx, nil, hold)
		id = decodeSeedanceFundsCreateID(t, fx.submitCreateBody(`{"model":"customer-video","content":[{"type":"text","text":"A landscape"}]}`))
		fx.queryBodyRes.Store(`{"task_id":"jd-task-1","task_status":"failed","error":{"code":400,"message":"rejected"}}`)
	}
	return fx, id, hold
}

func TestLinkPluginDigestFailurePreservesHoldUntilTrustedObservation(t *testing.T) {
	for _, key := range []string{jsplugin.SeedancePluginKey, jsplugin.MinimaxPluginKey} {
		t.Run(key, func(t *testing.T) {
			fx, id, hold := newPendingLinkTask(t, key)
			row, err := model.GetLinkPluginMetadata(key, "")
			require.NoError(t, err)
			digest := row.SourceHash
			require.NoError(t, fx.db.Model(row).Update("source_hash", strings.Repeat("0", 64)).Error)
			fx.pollOnce(id)
			// Seedance resolves while parsing the response, MiniMax before sending.
			if key == jsplugin.SeedancePluginKey {
				assert.EqualValues(t, 1, fx.queryCalls.Load())
			} else {
				assert.Zero(t, fx.queryCalls.Load())
			}
			pending := fx.loadTask(id)
			require.Equal(t, model.TaskStatusReconciliationRequired, pending.Status)
			assert.Equal(t, model.TaskBillingStatePending, pending.BillingState)
			assert.Equal(t, seedanceFundsInitialQuota-hold, fx.userQuota())
			remain, used := fx.tokenQuota()
			assert.Equal(t, seedanceFundsInitialQuota-hold, remain)
			assert.Equal(t, hold, used)
			assert.Empty(t, fx.logsByType()[model.LogTypeRefund])

			require.NoError(t, fx.db.Model(row).Update("source_hash", digest).Error)
			before := fx.queryCalls.Load()
			fx.pollOnce(id)
			assert.Equal(t, before+1, fx.queryCalls.Load())
			failed := fx.loadTask(id)
			assert.Equal(t, model.TaskStatus(model.TaskStatusFailure), failed.Status)
			assert.Equal(t, model.TaskBillingStateSettled, failed.BillingState)
			fx.pollOnce(id)
			assert.Equal(t, seedanceFundsInitialQuota, fx.userQuota())
			remain, used = fx.tokenQuota()
			assert.Equal(t, seedanceFundsInitialQuota, remain)
			assert.Zero(t, used)
			refunds := fx.logsByType()[model.LogTypeRefund]
			require.Len(t, refunds, 1)
			assert.Equal(t, hold, refunds[0].Quota)
			assert.EqualValues(t, 1, fx.createCalls.Load())
		})
	}
}

func TestLinkPluginChangeBlocksNewAttemptsOnly(t *testing.T) {
	for _, change := range []string{"disable", "rollback"} {
		t.Run(change, func(t *testing.T) {
			fx := newSeedanceFundsFixtureOnDatabase(t, openTaskDialectDatabase, &model.ErrorEvent{})
			row, err := model.GetLinkPluginMetadata(jsplugin.SeedancePluginKey, "")
			require.NoError(t, err)

			// The request has pinned its version before the other node's change.
			fx.onInterpose(func(*gin.Context) {
				if change == "disable" {
					require.NoError(t, model.SetTaskPluginEnabled(row.Key, false))
					return
				}
				// Rollback leaves the previous version enabled but no longer active.
				require.NoError(t, fx.db.Model(&model.TaskPlugin{}).Where("id = ?", row.Id).Update("active", false).Error)
				require.NoError(t, fx.db.Create(&model.TaskPlugin{Key: row.Key, Version: "1.0.1", APIVersion: 1,
					Source: deploymentOldSource, Active: true, Enabled: true}).Error)
			})
			id := decodeSeedanceFundsCreateID(t, fx.submitCreate())
			// A sync that started before the change may still publish the hot row.
			require.NoError(t, seedanceplugin.Default.SyncSnapshot(t.Context(), []model.TaskPlugin{*row}))
			assert.Contains(t, fx.submitCreate(), "seedance_plugin_unavailable")
			var count int64
			require.NoError(t, fx.db.Model(&model.TaskCreateAttempt{}).Count(&count).Error)
			assert.EqualValues(t, 1, count)
			assert.EqualValues(t, 1, fx.createCalls.Load())
			assert.Equal(t, seedanceFundsInitialQuota-seedanceFundsHold, fx.userQuota())
			remain, used := fx.tokenQuota()
			assert.Equal(t, seedanceFundsInitialQuota-seedanceFundsHold, remain)
			assert.Equal(t, seedanceFundsHold, used)

			fx.queryBodyRes.Store(fmt.Sprintf(`{"id":"prov-task-1","status":"completed","video_url":%q}`, fx.server.URL+"/v/1.mp4"))
			fx.pollOnce(id)
			task := fx.loadTask(id)
			assert.EqualValues(t, model.TaskStatusSuccess, task.Status)
			assert.Equal(t, model.TaskBillingStateSettled, task.BillingState)
			assert.Equal(t, seedanceFundsInitialQuota-seedanceFundsHold, fx.userQuota())
			assert.Empty(t, fx.logsByType()[model.LogTypeRefund])
		})
	}
}

func TestLinkPluginReadFailureSkipsObservationAndRecovers(t *testing.T) {
	for _, key := range []string{jsplugin.SeedancePluginKey, jsplugin.MinimaxPluginKey} {
		t.Run(key, func(t *testing.T) {
			fx, id, hold := newPendingLinkTask(t, key)
			before := fx.loadTask(id)
			// Simulate another node picking up the task with an empty store.
			coldLinkStores(t)
			reads := 0
			require.NoError(t, fx.db.Callback().Query().Before("gorm:query").Register("test:link_read_failure", func(tx *gorm.DB) {
				if _, ok := tx.Statement.Dest.(*model.TaskPlugin); !ok {
					return
				}
				reads++
				if reads == 1 || reads == 3 { // first metadata read, then the cold artifact read
					tx.AddError(errors.New("temporary storage failure"))
				}
			}))
			for range 2 {
				fx.pollOnce(id)
				stored := fx.loadTask(id)
				assert.Equal(t, before.Status, stored.Status)
				assert.Equal(t, before.FailReason, stored.FailReason)
				assert.Equal(t, before.PrivateData.PollFailures, stored.PrivateData.PollFailures)
				assert.Equal(t, model.TaskBillingStatePending, stored.BillingState)
				assert.Equal(t, seedanceFundsInitialQuota-hold, fx.userQuota())
				assert.Empty(t, fx.logsByType()[model.LogTypeRefund])
			}
			require.Equal(t, 3, reads)
			if key == jsplugin.SeedancePluginKey {
				fx.queryBodyRes.Store(fmt.Sprintf(`{"id":"prov-task-1","status":"completed","video_url":%q}`, fx.server.URL+"/v/1.mp4"))
			} else {
				fx.queryBodyRes.Store(minimaxSuccess)
			}
			fx.pollOnce(id)
			settled := fx.loadTask(id)
			assert.EqualValues(t, model.TaskStatusSuccess, settled.Status)
			assert.Equal(t, model.TaskBillingStateSettled, settled.BillingState)
			assert.Equal(t, seedanceFundsInitialQuota-hold, fx.userQuota())
			remain, used := fx.tokenQuota()
			assert.Equal(t, seedanceFundsInitialQuota-hold, remain)
			assert.Equal(t, hold, used)
			assert.Empty(t, fx.logsByType()[model.LogTypeRefund])
			assert.EqualValues(t, 1, fx.createCalls.Load())
		})
	}
}

func coldLinkStores(t *testing.T) {
	t.Helper()
	seedance, minimax := seedanceplugin.Default, minimaxplugin.Default
	seedanceplugin.Default, minimaxplugin.Default = seedanceplugin.NewStore(), minimaxplugin.NewStore()
	t.Cleanup(func() { seedanceplugin.Default, minimaxplugin.Default = seedance, minimax })
}

func TestLinkPluginConcurrentPublishAndRefund(t *testing.T) {
	for _, key := range []string{jsplugin.SeedancePluginKey, jsplugin.MinimaxPluginKey} {
		t.Run(key, func(t *testing.T) {
			fx, id, hold := newPendingLinkTask(t, key)
			if !common.UsingMainDatabase(common.DatabaseTypeSQLite) {
				pool, err := fx.db.DB()
				require.NoError(t, err)
				pool.SetMaxOpenConns(4)
			}
			coldLinkStores(t)
			ctx := t.Context()
			row, err := model.GetLinkPluginMetadata(key, "")
			require.NoError(t, err)
			// Both workers have observed the same pending task before either
			// may commit a terminal result. Publication shares their cold store.
			first, second := fx.loadTask(id), fx.loadTask(id)
			start := make(chan struct{})
			done := make(chan error, 3)
			for _, task := range []*model.Task{&first, &second} {
				go func() {
					<-start
					done <- service.RefreshVideoTask(ctx, task)
				}()
			}
			go func() {
				<-start
				if key == jsplugin.SeedancePluginKey {
					done <- seedanceplugin.Default.SyncSnapshot(ctx, []model.TaskPlugin{*row})
				} else {
					done <- minimaxplugin.Default.SyncSnapshot(ctx, []model.TaskPlugin{*row})
				}
			}()
			close(start)
			for range 3 {
				assert.NoError(t, <-done)
			}
			version, issues := describeTypedExtensionByKey(key)
			assert.Empty(t, issues)
			assert.Equal(t, row.Version, version)
			assert.EqualValues(t, 1, fx.createCalls.Load())
			assert.EqualValues(t, 2, fx.queryCalls.Load())
			task := fx.loadTask(id)
			assert.EqualValues(t, model.TaskStatusFailure, task.Status)
			assert.Equal(t, model.TaskBillingStateSettled, task.BillingState)
			assert.Equal(t, seedanceFundsInitialQuota, fx.userQuota())
			remain, used := fx.tokenQuota()
			assert.Equal(t, seedanceFundsInitialQuota, remain)
			assert.Zero(t, used)
			refunds := fx.logsByType()[model.LogTypeRefund]
			require.Len(t, refunds, 1)
			assert.Equal(t, hold, refunds[0].Quota)
		})
	}
}
