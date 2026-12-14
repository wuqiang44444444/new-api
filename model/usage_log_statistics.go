package model

import (
	"context"
	"time"
)

type UsageLogRate struct {
	Rpm   int64 `json:"rpm"`
	Tpm   int64 `json:"tpm"`
	Start int64 `json:"start_timestamp"`
	End   int64 `json:"end_timestamp"`
}

type UsageLogSummary struct {
	Total int64 `json:"total"`
	Quota int   `json:"quota"`
}

func GetUsageLogRate(ctx context.Context, userID int, filter LogFilter) (UsageLogRate, error) {
	return usageLogRateAt(ctx, userID, filter, time.Now().Unix())
}

func usageLogRateAt(ctx context.Context, userID int, filter LogFilter, now int64) (result UsageLogRate, err error) {
	if filter.Type != LogTypeUnknown && filter.Type != LogTypeConsume {
		return UsageLogRate{Start: now - 60, End: now}, nil
	}
	observation := observeUsageLogRead("rate")
	// The live window never consults the page snapshot or historical archive.
	filter.StartTimestamp, filter.EndTimestamp = 0, now
	filter.Type = LogTypeConsume
	query, err := filter.apply(LOG_DB.WithContext(ctx).Model(&Log{}))
	if err != nil {
		return result, err
	}
	if userID > 0 {
		query = query.Where("logs.user_id = ?", userID)
	}
	observation.stage("rate")
	err = query.Where("logs.created_at > ?", now-60).Select(usageLogRateColumns).Scan(&result).Error
	result.Start, result.End = now-60, now
	observation.finish(ctx, err)
	return result, err
}

const usageLogRateColumns = "COUNT(*) AS rpm, COALESCE(SUM(prompt_tokens), 0) + COALESCE(SUM(completion_tokens), 0) AS tpm"

func GetUsageLogSummary(ctx context.Context, userID int, filter LogFilter, maxRange int64) (UsageLogSummary, error) {
	result, err := logRangeStatistics(ctx, userID, filter, maxRange, true, false)
	return UsageLogSummary{Total: result.Total, Quota: result.Quota}, err
}
