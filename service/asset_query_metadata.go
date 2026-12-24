package service

import (
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func hostedAssetTimestamp(seconds int64) string {
	if seconds <= 0 {
		return ""
	}
	return time.Unix(seconds, 0).UTC().Format(time.RFC3339)
}

func assetTimeMicros(raw string) int64 {
	ts, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return 0
	}
	return max(ts.UnixMicro(), 0)
}

func providerTimes(created, updated string) model.AssetTimes {
	return model.AssetTimes{ProviderCreateTime: assetTimeMicros(created), ProviderUpdateTime: assetTimeMicros(updated)}
}

func mergeAssetTimes(saved, fresh model.AssetTimes) model.AssetTimes {
	if fresh.ProviderCreateTime == 0 {
		fresh.ProviderCreateTime = saved.ProviderCreateTime
	}
	fresh.ProviderUpdateTime = max(saved.ProviderUpdateTime, fresh.ProviderUpdateTime)
	return fresh
}

func recordAssetInference(c *gin.Context, task *model.Task) {
	upstream := c.GetStringSlice("authorized_video_asset_keys")
	if len(upstream) == 0 && len(task.PrivateData.HostedMedia) == 0 {
		return
	}
	hosted := make([]string, 0, len(task.PrivateData.HostedMedia))
	for _, fact := range task.PrivateData.HostedMedia {
		hosted = append(hosted, fact.AssetID)
	}
	if err := model.RecordAssetInference(task.UserId, hosted, upstream, time.Unix(task.SubmitTime, 0).UnixMicro()); err != nil {
		common.SysError("asset last inference time update failed")
	}
}
