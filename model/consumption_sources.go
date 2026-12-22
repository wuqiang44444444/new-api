package model

import (
	"context"
	"maps"
	"slices"
	"strings"
)

// Only interrupted calls need a channel address for administrator sync.
// The captured credential scope limits which address may be used.
func consumptionReceiptAddresses(ctx context.Context, calls map[int64]upstreamCancellationLog, logs []consumptionLogRow) (map[int64]string, error) {
	out := map[int64]string{}
	channels := map[int]bool{}
	for _, l := range logs {
		if calls[int64(l.Id)].AdminInfo.Call.Scope != "" {
			channels[l.ChannelId] = true
		}
	}
	if len(channels) > 0 {
		// Only a matching frozen credential scope proves a historical base URL.
		var rows []Channel
		if err := usageReportMainDB(ctx).WithContext(ctx).Select("id", "type", "base_url", "key").Where("id IN ?", slices.Collect(maps.Keys(channels))).Find(&rows).Error; err != nil {
			return nil, err
		}
		byScope := map[int]map[string]string{}
		for _, ch := range rows {
			base := UpstreamUsageBaseURL(ch.GetBaseURL())
			if base == nil {
				continue
			}
			byScope[ch.Id] = map[string]string{}
			for _, key := range ch.GetKeys() {
				if key != "" {
					byScope[ch.Id][UpstreamUsageCredentialScope(base, key)] = base.String()
					byScope[ch.Id][LegacyUpstreamUsageCredentialScope(base, key)] = base.String()
				}
			}
		}
		for _, l := range logs {
			id := int64(l.Id)
			out[id] = byScope[l.ChannelId][calls[id].AdminInfo.Call.Scope]
		}
	}
	return out, nil
}

func consumptionSessionLogs(ctx context.Context, caches []consumptionSessionRow) (map[string]*Log, error) {
	out := map[string]*Log{}
	owners := map[string]ArkPrefixCache{}
	keys := make([]string, 0, len(caches))
	var start, end int64
	for _, c := range caches {
		if c.TokenID <= 0 || c.UserID <= 0 {
			continue
		}
		owners[c.ID] = c.ArkPrefixCache
		if c.InferenceLog != "" || c.InferenceSettledAt <= 0 || c.CreatedAt <= 0 {
			continue
		}
		if start == 0 || c.CreatedAt < start {
			start = c.CreatedAt
		}
		end = max(end, c.CreatedAt)
		keys = append(keys, "ark-session:"+strings.TrimPrefix(c.ID, ArkSessionCacheIDPrefix))
	}
	if len(keys) == 0 {
		return out, nil
	}
	scope := archiveLogScope{sessionKeys: keys}
	src, closeRead, err := archiveReadDB(context.WithValue(ctx, archiveLogScopeKey{}, scope), usageReportLogDB(ctx), start, end, 0)
	if err != nil {
		return nil, err
	}
	defer closeRead()
	var logs []Log
	if err := src.Select("id,request_id,user_id,token_id,other").Where("request_id IN ? AND created_at BETWEEN ? AND ?", keys, start, end).Find(&logs).Error; err != nil {
		return nil, err
	}
	for i, l := range logs {
		id := ArkSessionCacheIDPrefix + strings.TrimPrefix(l.RequestId, "ark-session:")
		if c, ok := owners[id]; ok && c.UserID == l.UserId && c.TokenID == l.TokenId {
			out[id] = &logs[i]
		}
	}
	return out, nil
}
