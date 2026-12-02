package model

import (
	"context"
	"errors"
	"slices"
	"sort"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// UpstreamUsageBinding owns the association between a supplier call and one
// consumption row. Evidence is populated when Root attests a historical mapping.
type UpstreamUsageBinding struct {
	LogID       int64  `gorm:"primaryKey;autoIncrement:false"`
	Identity    string `gorm:"size:64;uniqueIndex;not null"`
	ChannelID   int
	RequestID   string `gorm:"size:64"`
	CallID      string `gorm:"size:128"`
	Scope       string `gorm:"size:64"`
	Evidence    string `gorm:"size:24"`
	EvidenceRef string `gorm:"size:128"`
	ActorID     int
	BoundAt     int64
}

func (b UpstreamUsageBinding) call() UpstreamUsageCall {
	return UpstreamUsageCall{ID: b.CallID, Scope: b.Scope, Version: 2}
}

func upstreamUsageBindings(ctx context.Context, ids []int64) (map[int64]UpstreamUsageBinding, error) {
	var rows []UpstreamUsageBinding
	if len(ids) > 0 {
		if err := usageReportMainDB(ctx).WithContext(ctx).Where("log_id IN ?", ids).Find(&rows).Error; err != nil {
			return nil, err
		}
	}
	bindings := make(map[int64]UpstreamUsageBinding, len(rows))
	for _, row := range rows {
		bindings[row.LogID] = row
	}
	return bindings, nil
}

func claimUpstreamUsageBinding(tx *gorm.DB, row UpstreamUsageBinding) error {
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
		return err
	}
	var owner UpstreamUsageBinding
	err := lockForUpdate(tx).Where("log_id = ? AND identity = ?", row.LogID, row.Identity).Take(&owner).Error
	if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && (owner.ChannelID != row.ChannelID || owner.RequestID != row.RequestID) {
		return ErrUpstreamUsageBindingConflict
	}
	return err
}

func SaveUpstreamUsageBindings(ctx context.Context, rows []UpstreamUsageBinding, legacyScope string) (int, error) {
	sort.Slice(rows, func(i, j int) bool { return rows[i].LogID < rows[j].LogID })
	added := 0
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, row := range rows {
			row.Identity = upstreamUsageIdentity(row.call())
			owner := UpstreamUsageBinding{LogID: row.LogID, Identity: row.Identity, ChannelID: row.ChannelID,
				RequestID: row.RequestID, CallID: row.CallID, Scope: row.Scope}
			if err := claimUpstreamUsageBinding(tx, owner); err != nil {
				return err
			}
			identities := []string{row.Identity}
			if legacyScope != "" {
				identities = append(identities, legacyUpstreamUsageIdentity(legacyScope, row.CallID))
			}
			var receipts []UpstreamUsageReceipt
			if err := tx.Where("log_id = ? OR identity IN ?", row.LogID, identities).Limit(2).Find(&receipts).Error; err != nil {
				return err
			}
			if len(receipts) > 0 && (len(receipts) > 1 || receipts[0].LogID != row.LogID ||
				!slices.Contains(identities, receipts[0].Identity) || receipts[0].ChannelID != row.ChannelID || receipts[0].RequestID != row.RequestID) {
				return ErrUpstreamUsageBindingConflict
			}
			attested := tx.Model(&owner).Where("evidence = ?", "").Updates(map[string]any{
				"evidence": row.Evidence, "evidence_ref": row.EvidenceRef, "actor_id": row.ActorID, "bound_at": row.BoundAt,
			})
			if attested.Error != nil {
				return attested.Error
			}
			added += int(attested.RowsAffected)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return added, nil
}

var ErrUpstreamUsageBindingConflict = errors.New("upstream usage binding conflicts with existing evidence")
