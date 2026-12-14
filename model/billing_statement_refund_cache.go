package model

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"

	"github.com/QuantumNous/new-api/common"
)

type billingRefundReferenceCacheKey struct{}
type billingRefundReferenceStamp struct {
	generation int64
	digest     [32]byte
}
type billingRefundReferenceEntry struct {
	userID, tokenID int
	stamp           billingRefundReferenceStamp
	counts          map[int64]int
}
type billingRefundReferenceCache struct {
	mu       sync.Mutex
	entries  map[string]billingRefundReferenceEntry
	capacity int
	used     int
	invalid  bool
}

// WithBillingStatementRefundReferenceCache scopes reuse to one export/version
// operation. No process/global cache or new source of truth is introduced.
// Split databases use the uncached reader because they cannot share a snapshot.
func WithBillingStatementRefundReferenceCache(ctx context.Context) context.Context {
	if _, ok := ctx.Value(billingRefundReferenceCacheKey{}).(*billingRefundReferenceCache); ok {
		return ctx
	}
	return context.WithValue(ctx, billingRefundReferenceCacheKey{}, &billingRefundReferenceCache{
		entries: make(map[string]billingRefundReferenceEntry), capacity: 20000,
	})
}

// ValidateBillingStatementRefundReferenceCache is the publication fence: a
// refund can change after the last batch that used its cached reference.
func ValidateBillingStatementRefundReferenceCache(ctx context.Context) error {
	cache, ok := ctx.Value(billingRefundReferenceCacheKey{}).(*billingRefundReferenceCache)
	if !ok {
		return nil
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.invalid {
		return ErrBillingStatementVersionConflict
	}
	for _, entry := range cache.entries {
		stamp, err := billingRefundReferenceSourceStamp(ctx, entry.userID, entry.tokenID)
		if err != nil {
			cache.invalid = true
			return err
		}
		if stamp != entry.stamp {
			cache.invalid = true
			return ErrBillingStatementVersionConflict
		}
	}
	return nil
}

func (cache *billingRefundReferenceCache) count(ctx context.Context, userID, tokenID int, ids []int64) (map[int64]int, error) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	scope := fmt.Sprintf("refund:%d:%d", userID, tokenID)
	entry, found := cache.entries[scope]
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cache.invalid {
		return nil, ErrBillingStatementVersionConflict
	}
	if found {
		result := make(map[int64]int, len(ids))
		complete := true
		for _, id := range ids {
			count, ok := entry.counts[id]
			if !ok {
				complete = false
				break
			}
			result[id] = count
		}
		if complete {
			return result, nil
		}
	}
	stamp, err := billingRefundReferenceSourceStamp(ctx, userID, tokenID)
	if err != nil {
		if !found && errors.Is(err, ErrBillingStatementSourceIncomplete) {
			// Existing partial retention permits an unfrozen export, but cannot
			// certify reuse. Continue the original full reference verification.
			return scanBillingStatementRefundReferences(ctx, userID, tokenID, ids, 0)
		}
		return nil, err
	}
	if found {
		if stamp != entry.stamp {
			return nil, ErrBillingStatementVersionConflict
		}
	}
	remaining := max(cache.capacity-cache.used-1, 0)
	counts, err := scanBillingStatementRefundReferences(ctx, userID, tokenID, ids, remaining)
	if err != nil {
		return nil, err
	}
	after, err := billingRefundReferenceSourceStamp(ctx, userID, tokenID)
	if err != nil {
		return nil, err
	}
	if stamp != after {
		return nil, ErrBillingStatementVersionConflict
	}
	if !found && remaining > 0 {
		entry = billingRefundReferenceEntry{userID: userID, tokenID: tokenID, stamp: stamp, counts: make(map[int64]int)}
		cache.entries[scope] = entry
		cache.used++
	}
	for id, count := range counts {
		if _, exists := entry.counts[id]; !exists && cache.used < cache.capacity && entry.counts != nil {
			entry.counts[id] = count
			cache.used++
		}
	}
	// The current batch always gets its fully verified counts, even when
	// bounded cache space is exhausted. A later miss scans rather than guesses.
	result := make(map[int64]int, len(ids))
	for _, id := range ids {
		result[id] = counts[id]
	}
	return result, nil
}

func billingRefundReferenceSourceStamp(ctx context.Context, userID, tokenID int) (billingRefundReferenceStamp, error) {
	var stamp billingRefundReferenceStamp
	var m BillingStatementMaintenance
	if err := DB.WithContext(ctx).First(&m, billingStatementMaintenanceRowID).Error; err != nil {
		return stamp, err
	}
	if m.Enabled {
		return stamp, ErrBillingStatementVersionConflict
	}
	stamp.generation = m.Generation
	source, closeSource, err := archiveLogDB(ctx, LogFilter{Type: LogTypeRefund, TokenID: tokenID}, userID)
	if err != nil {
		return stamp, err
	}
	defer closeSource()
	rows, err := source.Model(&Log{}).Select("id,created_at,other").Where("user_id=? AND token_id=? AND type=?", userID, tokenID, LogTypeRefund).Order("id,created_at").Rows()
	if err != nil {
		return stamp, err
	}
	defer rows.Close()
	h := sha256.New()
	for rows.Next() {
		var id, at int64
		var other *string
		if err := rows.Scan(&id, &at, &other); err != nil {
			return stamp, err
		}
		b, err := common.Marshal([]any{id, at, other})
		if err != nil {
			return stamp, err
		}
		h.Write(b)
	}
	copy(stamp.digest[:], h.Sum(nil))
	return stamp, rows.Err()
}
