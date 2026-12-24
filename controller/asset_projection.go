package controller

import (
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func actionGroupType(kind string) string {
	if kind == model.AssetKindRealPerson {
		return "LivenessFace"
	}
	return "AIGC"
}

func actionCreatedAt(unixSeconds int64) string {
	return time.Unix(unixSeconds, 0).UTC().Format(time.RFC3339)
}

// Do not substitute a catalog timestamp for a missing provider timestamp.
func addActionTimes(row gin.H, created, updated, inferred string) {
	row["ProjectName"] = "default"
	if created != "" {
		row["CreateTime"] = created
	}
	if updated != "" {
		if timestamp, err := time.Parse(time.RFC3339Nano, updated); err == nil {
			row["UpdateTime"] = timestamp.UTC().Format(time.RFC3339)
		}
	}
	if inferred != "" {
		row["LastInferenceTime"] = inferred
	}
}

type hostedAssetDates struct {
	ProjectName       string `json:"project_name"`
	CreateTime        string `json:"create_time,omitempty"`
	UpdateTime        string `json:"update_time,omitempty"`
	LastInferenceTime string `json:"last_inference_time,omitempty"`
}

func hostedDates(times model.AssetTimes, last int64) hostedAssetDates {
	return hostedAssetDates{
		ProjectName:       "default",
		CreateTime:        model.AssetTimestamp(times.ProviderCreateTime),
		UpdateTime:        model.AssetTimestamp(times.ProviderUpdateTime),
		LastInferenceTime: model.AssetTimestamp(last),
	}
}
