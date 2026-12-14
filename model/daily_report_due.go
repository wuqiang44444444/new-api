package model

import (
	"crypto/sha256"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func reportReviewAt(start int64) int64 {
	return start + 2*billingReportDaySeconds + dailyReportCloseDelay
}

func lockReportHeads(tx *gorm.DB, days []int64) error {
	if len(days) == 0 {
		return nil
	}
	var heads []billingReportHead
	return lockForUpdate(tx).Select("start").Where("start IN ?", days).Order("start").Find(&heads).Error
}

// The page fingerprint suppresses repeated overlap notifications only. It
// never establishes equality of published facts or authorizes confirmation.
func reportSourcePage(generation string, ids []int64) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprint(generation, ids))))
}

func ordinaryReportDay(db *gorm.DB, day int64) (bool, error) {
	var n int64
	err := db.Table("billing_report_heads h").Joins("JOIN billing_report_generations g ON g.id=h.generation AND g.start=h.start").
		Joins("JOIN usage_report_days u ON u.start=h.start").
		Where("h.start=? AND h.as_of>=? AND u.as_of>=? AND g.published=? AND g.incomplete=? AND u.incomplete=? AND COALESCE(g.historical_source,'')='' AND COALESCE(u.historical_source,'')=''", day, day+86400+dailyReportCloseDelay, day+86400+dailyReportCloseDelay, true, false, false).
		Where("g.original_replay_version=? AND g.detail_projection_version=? AND u.meter_version=?", CustomerOriginalReplayVersion, CustomerBillingDetailProjectionVersion, usageReportMeterVersion).Count(&n).Error
	return n == 1, err
}

// The caller holds the day head. Keep an already claimed revision stable:
// new automatic work is promoted on acknowledgement, never by invalidating
// the in-flight projection. Explicit approvals retain their own contracts.
func mergeReportSource(tx *gorm.DB, next billingReportRebuild) error {
	if BillingStatementsPaused() {
		return ErrBillingStatementMaintenanceActive
	}
	if next.RequestedAt == 0 {
		next.RequestedAt = time.Now().UnixNano()
	}
	var old billingReportRebuild
	if err := lockForUpdate(tx).Where("start=?", next.Start).Limit(1).Find(&old).Error; err != nil {
		return err
	}
	if old.Start == 0 {
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&next).Error
	}
	if old.OriginalReplayVersion > 0 {
		return queueFullDailyReportRebuilds(tx, []int64{next.Start}, next.RequestedAt, false)
	}
	if old.RepairKind != "" {
		// Never widen the approved repair. Check the other projection and late
		// arrivals immediately after this approval is consumed or discarded.
		if old.FollowupAt != 0 {
			return nil
		}
		return tx.Model(&old).Updates(map[string]any{"followup_at": max(old.RequestedAt+1, next.RequestedAt), "source_page": next.SourcePage}).Error
	}
	changes := map[string]any{}
	if old.CheckAfter > 0 && next.CheckAfter == 0 {
		changes["check_after"] = 0
	}
	if next.SourcePage == "" || old.SourcePage != next.SourcePage {
		changes["source_page"] = next.SourcePage
		if old.Claimed && old.FollowupAt == 0 {
			changes["followup_at"] = max(old.RequestedAt+1, next.RequestedAt)
		}
	}
	if len(changes) == 0 {
		return nil
	}
	return tx.Model(&old).Updates(changes).Error
}

// A conditional update keeps the newer request in the same row and in the
// same transaction that releases the previous revision.
func acknowledgeReportRequest(query *gorm.DB) *gorm.DB {
	var request billingReportRebuild
	pending := lockForUpdate(query.Session(&gorm.Session{})).Select("followup_at").Where("followup_at>0").Limit(1).Find(&request)
	if pending.Error != nil {
		return pending
	}
	if request.FollowupAt > 0 {
		return query.Model(&billingReportRebuild{}).Where("followup_at=?", request.FollowupAt).Updates(map[string]any{
			"requested_at": request.FollowupAt, "followup_at": 0, "claimed": false, "source_check": true,
			"repair_kind": "", "expected_generation": "", "original_replay_version": 0, "detail_projection_version": 0,
		})
	}
	return query.Where("COALESCE(followup_at,0)=0").Delete(&billingReportRebuild{})
}
