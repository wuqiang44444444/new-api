package controller

import (
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUpstreamVideoReferencesRejectedBeforePreparation(t *testing.T) {
	for _, tc := range []struct{ name, kind, slot string }{
		{"unknown", "image", "image"}, {"foreign", "video", "video"}, {"deleted", "audio", "audio"},
		{"scope", "image", "image"}, {"wrong type", "image", "video"}, {"library disabled", "image", "image"},
		{"lookup unavailable", "image", "image"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := seedanceDraftFixture(t, dto.VideoUpstreamProtocolJDCloudModelArkV3, "sdan-2.5-tdapi")
			var calls atomic.Int32
			ch := jdImageChannel(t, fx, dto.AssetUpstreamProtocolJDCloud, func(w http.ResponseWriter, _ *http.Request) { calls.Add(1); w.WriteHeader(500) })
			require.NoError(t, fx.db.AutoMigrate(&model.UpstreamAsset{}))
			scope, err := model.ChannelAssetReuseScope(ch.Id)
			require.NoError(t, err)
			require.NoError(t, fx.db.Create(&model.ChannelDefaultAssetGroup{ChannelID: ch.Id, ProviderGroupID: "internal"}).Error)
			owner := fx.userID
			if tc.name == "foreign" {
				owner++
			}
			const id = "private-test-id"
			if tc.name != "unknown" {
				require.NoError(t, model.RecordUpstreamAsset(owner, scope, model.AssetSummary{ID: id, MediaType: tc.kind, Status: "ready"}))
			}
			want := 400
			switch tc.name {
			case "deleted":
				require.NoError(t, model.RefreshUpstreamAsset(owner, scope, id, "", "deleted"))
			case "scope":
				require.NoError(t, fx.db.Model(&model.ChannelAssetScopeIdentity{}).Where("channel_id = ?", ch.Id).Update("identity", common.GetUUID()).Error)
			case "library disabled":
				settings := ch.GetOtherSettings()
				settings.AssetUpstreamProtocol = dto.AssetUpstreamProtocolNone
				ch.SetOtherSettings(settings)
				require.NoError(t, fx.db.Save(ch).Error)
			case "lookup unavailable":
				require.NoError(t, fx.db.Migrator().DropTable(&model.UpstreamAsset{}))
				want = 503
			}
			field := tc.slot + "_url"
			data, err := common.Marshal(map[string]any{"model": "customer-video", "duration": 4, "content": []any{
				map[string]any{"type": "image_url", "role": "reference_image", "image_url": map[string]string{"url": "https://1.1.1.1/first.png"}},
				map[string]any{"type": field, "role": "reference_" + tc.slot, field: map[string]string{"url": "asset://" + id}},
			}})
			require.NoError(t, err)
			balance := fx.userQuota()
			rec := jdVideoRequest(fx, http.MethodPost, jdVideoTasks, string(data))
			assert.Equal(t, want, rec.Code)
			if want == 400 {
				assert.Contains(t, rec.Body.String(), "invalid_video_parameter")
			}
			assert.NotContains(t, rec.Body.String(), id)
			assert.Zero(t, calls.Load())
			assert.Equal(t, balance, fx.userQuota())
			for _, table := range []any{&model.TaskCreateAttempt{}, &model.Task{}} {
				var count int64
				require.NoError(t, fx.db.Model(table).Count(&count).Error)
				assert.Zero(t, count)
			}
		})
	}
}
