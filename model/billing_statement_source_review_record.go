package model

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

type BillingSourceVerification struct {
	Fingerprint       string `json:"fingerprint"`
	BackupEvidence    string `json:"backup_evidence"`
	RetentionEvidence string `json:"retention_evidence"`
}
type billingSourceAttestation struct {
	Version int                `json:"version"`
	UserID  int                `json:"user_id"`
	Start   int64              `json:"start"`
	Stamp   billingSourceStamp `json:"stamp"`
	BillingSourceVerification
	Actor      int   `json:"actor"`
	AuditID    int64 `json:"audit_id"`
	End        int64 `json:"end"`
	SnapshotAt int64 `json:"snapshot_at"`
}

func billingSourceReviewKey(user int, start int64) string {
	return fmt.Sprintf("source-review:%d:%d", user, start)
}

func RecordBillingSourceVerification(ctx context.Context, user int, start, end int64, input BillingSourceVerification, actor int) error {
	if BillingStatementsPaused() {
		return ErrBillingStatementMaintenanceActive
	}
	input.BackupEvidence = strings.TrimSpace(input.BackupEvidence)
	input.RetentionEvidence = strings.TrimSpace(input.RetentionEvidence)
	if actor <= 0 || input.BackupEvidence == "" || input.RetentionEvidence == "" || len(input.BackupEvidence) > 4000 || len(input.RetentionEvidence) > 4000 {
		return ErrBillingStatementSourceIncomplete
	}
	r, err := GetBillingSourceReview(ctx, user, start, end)
	if err != nil {
		return err
	}
	if input.Fingerprint != r.Fingerprint {
		return ErrBillingStatementVersionConflict
	}
	if r.Retention == BillingStatementRetentionPartial || r.Blockers > 0 || r.Pending > 0 {
		return ErrBillingStatementSourceIncomplete
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockBillingSourceReview(ctx, tx, r); err != nil {
			return err
		}
		// Review decisions may have changed after the scan. Re-read them under
		// the maintenance lock shared with decision writes.
		if err := loadBillingSourceReviewNotes(ctx, tx, r); err != nil {
			return err
		}
		if r.Retention == BillingStatementRetentionPartial || r.Blockers > 0 || r.Pending > 0 {
			return ErrBillingStatementSourceIncomplete
		}

		if err := checkStatementGaps(tx, user, start); err != nil {
			return err
		}
		auditRaw, err := common.Marshal(input)
		if err != nil {
			return err
		}
		audit := BillingStatementAudit{Action: "verify_source_retention", ActorId: actor, IdempotencyKey: billingSourceReviewKey(user, start), Reason: string(auditRaw), Result: "intact", CreatedAt: nowSeconds()}
		if err := tx.Create(&audit).Error; err != nil {
			return err
		}
		a := billingSourceAttestation{Version: 4, AuditID: audit.ID, UserID: user, Start: start, End: end, Stamp: r.stamp, Actor: actor, SnapshotAt: r.CapturedAt, BillingSourceVerification: input}
		if err := checkStatementReviewer(tx, a); err != nil {
			return err
		}
		raw, err := common.Marshal(a)
		if err != nil {
			return err
		}
		return upsertBillingStatementRetentionTx(tx, user, start, BillingStatementRetentionIntact, string(raw), nowSeconds())
	}, billingSourceWriteTxOptions())
}

// An old free-text attestation cannot authorize the new reviewed workflow.
// Already confirmed versions return before this check in the existing path.
func verifyBillingSourceAttestation(ctx context.Context, tx *gorm.DB, r BillingStatementRetention) error {
	if BillingStatementsPaused() {
		return ErrBillingStatementMaintenanceActive
	}
	if err := checkStatementGaps(tx.WithContext(ctx), r.UserId, r.PeriodStart); err != nil {
		return err
	}
	var a billingSourceAttestation
	if common.UnmarshalJsonStr(string(r.Detail), &a) != nil || a.Version != 4 || a.AuditID <= 0 || a.End != statementMonthEnd(r.PeriodStart)-1 || a.Actor <= 0 || a.SnapshotAt <= 0 || a.BackupEvidence == "" || a.RetentionEvidence == "" || a.UserID != r.UserId || a.Start != r.PeriodStart || a.Fingerprint == "" {
		return ErrBillingStatementSourceIncomplete
	}
	var m BillingStatementMaintenance
	if err := tx.WithContext(ctx).First(&m, billingStatementMaintenanceRowID).Error; err != nil {
		return err
	}
	if m.Enabled || m.Generation != a.Stamp.Generation || a.Stamp.Parser != BillingStatementParserVersion {
		return ErrBillingStatementSourceIncomplete
	}
	var audit BillingStatementAudit
	if err := tx.Where("id = ? AND action = ? AND actor_id = ? AND idempotency_key = ? AND result = ?", a.AuditID, "verify_source_retention", a.Actor, billingSourceReviewKey(r.UserId, r.PeriodStart), "intact").Limit(1).Find(&audit).Error; err != nil {
		return err
	}
	var input BillingSourceVerification
	if audit.ID == 0 || audit.CreatedAt < a.SnapshotAt || common.UnmarshalJsonStr(audit.Reason, &input) != nil || input != a.BillingSourceVerification {
		return ErrBillingStatementSourceIncomplete
	}
	return checkStatementReviewer(tx, a)
}

func checkStatementReviewer(tx *gorm.DB, a billingSourceAttestation) error {
	var handoff BillingStatementAudit
	if err := tx.Select("id", "created_at").Where("action=? AND actor_id=0 AND reason=?", "maintenance_end", statementHandoffReason).Order("id desc").Limit(1).Find(&handoff).Error; err != nil {
		return err
	}
	if handoff.ID == 0 {
		return nil
	}
	if a.AuditID <= handoff.ID || a.SnapshotAt < handoff.CreatedAt || a.BackupEvidence == a.RetentionEvidence {
		return ErrBillingStatementSourceIncomplete
	}
	var admins int64
	if err := tx.Model(&User{}).Where("id=? AND role>=? AND status=?", a.Actor, common.RoleRootUser, common.UserStatusEnabled).Count(&admins).Error; err != nil {
		return err
	}
	if admins != 1 {
		return ErrBillingStatementSourceIncomplete
	}
	return nil
}

const (
	billingStatementSourceLogsCleaned    = "source logs cleaned"
	billingStatementSourceLogWriteFailed = "source log write failed; verification required"
)

// DisplayReason exposes a stable reason for recognized partial markers without exposing the stored evidence.
func (r *BillingStatementRetention) DisplayReason() string {
	if r == nil || r.Status != BillingStatementRetentionPartial {
		return ""
	}
	switch r.Detail {
	case billingStatementSourceRevisionUnavailable:
		return "revision_write_failed"
	case billingStatementSourceLogsCleaned:
		return "logs_cleaned"
	case billingStatementSourceLogWriteFailed:
		return "log_write_failed"
	default:
		return ""
	}
}

// Effective retention keeps the UI and backend gate on the same contract.
func BillingStatementEffectiveRetention(ctx context.Context, r *BillingStatementRetention) (BillingStatementRetentionStatus, error) {
	if r == nil {
		return BillingStatementRetentionUnknown, nil
	}
	if r.Status == BillingStatementRetentionPartial {
		return r.Status, nil
	}
	err := verifyBillingSourceAttestation(ctx, DB, *r)
	if err == ErrBillingStatementSourceIncomplete || err == ErrBillingStatementMaintenanceActive {
		return BillingStatementRetentionUnknown, nil
	}
	if err != nil {
		return BillingStatementRetentionUnknown, err
	}
	// Status reads retain their original deadline. Only explicit reviews
	// and their writes may hold the longer reconciliation snapshot.
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	report, err := GetBillingSourceReview(ctx, r.UserId, r.PeriodStart, statementMonthEnd(r.PeriodStart)-1)
	if err != nil {
		return BillingStatementRetentionUnknown, err
	}
	return report.Retention, nil
}
