package model

import "gorm.io/gorm"

// UpstreamListOptions applies only to the two Action lists. Older callers
// retain the original catalog order, including its tie breaker.
type UpstreamListOptions struct {
	GroupIDs         []string
	SortByCreateTime bool
	Ascending        bool
}

func (opts UpstreamListOptions) filterGroups(q *gorm.DB, scope string) *gorm.DB {
	if len(opts.GroupIDs) == 0 {
		return q
	}
	keys := make([]string, len(opts.GroupIDs))
	for i, id := range opts.GroupIDs {
		keys[i] = assetRecordKey(scope, id)
	}
	return q.Where("group_key IN ?", keys)
}

func (opts UpstreamListOptions) order(q *gorm.DB, tieBreaker string) *gorm.DB {
	if !opts.SortByCreateTime {
		return q.Order("created_at DESC").Order(tieBreaker + " DESC")
	}
	// Older rows may have no provider timestamp. Keep the fallback local
	// to sorting; never expose a fabricated CreateTime in the response.
	direction := " DESC"
	if opts.Ascending {
		direction = " ASC"
	}
	return q.Order("CASE WHEN provider_create_time > 0 THEN provider_create_time ELSE created_at * 1000000 END" + direction).Order(tieBreaker + direction)
}
