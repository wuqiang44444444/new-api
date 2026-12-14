package model

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

var errStatementPreviewChanged = errors.New("statement preview no longer matches verified sources")

// No counter is maintained by log or task writers. The generation job compares
// independently obtained snapshots before and after producing the files.
type BillingStatementDependencyVector struct {
	UserID         int
	Start          int64
	Dependencies   BillingStatementJSON
	RevMaintenance int64
	policy         BillingStatementReadPolicy
}

func statementMonthEnd(start int64) int64 {
	return time.Unix(start, 0).In(billingStatementLocation).AddDate(0, 1, 0).Unix()
}

func statementDependencies(ctx context.Context, tx *gorm.DB, user int, start int64) (*BillingStatementDependencyVector, error) {
	if BillingStatementsPaused() {
		return nil, ErrBillingStatementMaintenanceActive
	}
	if user <= 0 || start != naturalMonthStartAt(start) {
		return nil, ErrBillingStatementVersionConflict
	}
	r, err := scanBillingSourceReview(ctx, tx, user, start, statementMonthEnd(start)-1, 64<<20)
	if err != nil {
		return nil, err
	}
	if r.RetentionNeedsReview {
		return nil, errors.Join(errStatementPreviewChanged, ErrBillingStatementSourceIncomplete)
	}
	if r.Retention != BillingStatementRetentionIntact && r.Retention != BillingStatementRetentionNone || r.Blockers != 0 || r.Pending != 0 || statementLogFailed(user, start) {
		return nil, ErrBillingStatementSourceIncomplete
	}
	var receipt BillingStatementRetention
	if err := tx.Where("user_id = ? AND period_start = ?", user, start).Take(&receipt).Error; err != nil {
		return nil, err
	}
	var heads []billingReportHead
	if err := tx.Where("start>=? AND start<?", start, statementMonthEnd(start)).Order("start").Find(&heads).Error; err != nil {
		return nil, err
	}
	raw, err := common.Marshal([]any{"source-v4", user, start, r.Fingerprint, heads, fmt.Sprintf("%x", sha256.Sum256([]byte(receipt.Detail)))})
	if err != nil {
		return nil, err
	}
	return &BillingStatementDependencyVector{UserID: user, Start: start, RevMaintenance: r.stamp.Generation, Dependencies: BillingStatementJSON(raw)}, nil
}

func SnapshotBillingStatementDependencyVector(ctx context.Context, user int, start int64, policies ...BillingStatementReadPolicy) (*BillingStatementDependencyVector, error) {
	var vec *BillingStatementDependencyVector
	var policy BillingStatementReadPolicy
	if len(policies) > 0 {
		policy = policies[0]
	}
	if policy.BeforeBatch != nil {
		ctx = context.WithValue(ctx, usageReportBatchGateKey{}, policy.BeforeBatch)
		if err := policy.BeforeBatch(ctx); err != nil {
			return nil, err
		}
	}
	err := withBillingComparisonSnapshot(ctx, func(ctx context.Context, tx *gorm.DB) error {
		var err error
		vec, err = statementDependencies(ctx, tx, user, start)
		return err
	})
	if err != nil {
		return nil, err
	}
	vec.policy = policy
	return vec, nil
}

func BillingStatementVectorChanged(ctx context.Context, v *BillingStatementDependencyVector) (bool, error) {
	if v == nil || v.Dependencies == "" || BillingStatementsPaused() {
		return true, nil
	}
	now, err := SnapshotBillingStatementDependencyVector(ctx, v.UserID, v.Start, v.policy)
	if errors.Is(err, ErrBillingStatementSourceIncomplete) || errors.Is(err, ErrBillingStatementMaintenanceActive) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return now.RevMaintenance != v.RevMaintenance || now.Dependencies != v.Dependencies, nil
}

func CheckBillingStatementSourceChanged(ctx context.Context, v *BillingStatementVersion) (bool, error) {
	return BillingStatementVectorChanged(ctx, &BillingStatementDependencyVector{UserID: v.UserId, Start: v.PeriodStart, RevMaintenance: v.RevMaintenance, Dependencies: v.Dependencies})
}

// Service supplies the exact objects whose bytes it has just verified.
type BillingConfirmationInput struct {
	Artifacts []BillingStatementArtifact
	Explain   BillingDraftExplainer
}
type billingConfirmationDay struct {
	Day        int64
	Generation string
	Attempt    int
	SnapshotAt int64
	Evidence   string
}
type billingConfirmationProof struct {
	Days         []billingConfirmationDay
	Check        billingDraftComparison
	Dependencies BillingStatementJSON
	Seal         string
}

func prepareBillingConfirmation(ctx context.Context, draft *BillingStatementVersion, input BillingConfirmationInput) (*billingConfirmationProof, error) {
	if len(input.Artifacts) == 0 || draft.PeriodEndExclusive != statementMonthEnd(draft.PeriodStart) || draft.PeriodEndExclusive > nowSeconds() {
		return nil, ErrBillingStatementSourceIncomplete
	}
	var proof billingConfirmationProof
	err := withBillingComparisonSnapshot(ctx, func(ctx context.Context, tx *gorm.DB) error {
		var v BillingStatementVersion
		if err := tx.Where("id = ? AND status = ?", draft.ID, BillingStatementVersionPending).Take(&v).Error; err != nil {
			return err
		}
		if !reflect.DeepEqual(v, *draft) {
			return ErrBillingStatementVersionConflict
		}
		cutoff := time.Now().UnixNano()
		vec, err := statementDependencies(ctx, tx, v.UserId, v.PeriodStart)
		if err != nil {
			return err
		}
		if vec.RevMaintenance != v.RevMaintenance || vec.Dependencies != v.Dependencies {
			return errors.Join(errStatementPreviewChanged, ErrBillingStatementVersionConflict)
		}
		proof.Dependencies = vec.Dependencies
		epoch, err := billingObservationEpoch(tx)
		if err != nil {
			return err
		}
		c := &proof.Check
		c.Maintenance, c.VersionID, c.SnapshotAt = epoch, v.ID, cutoff
		if err := compareBillingDraftSnapshot(ctx, tx, c, input.Explain, input.Artifacts); err != nil {
			return err
		}
		if c.ChangedLines != 0 || c.RefundConflicts != 0 || c.ProjectionConflict {
			return errors.Join(errStatementPreviewChanged, ErrBillingStatementSourceIncomplete)
		}
		if c.MissingDays != 0 || c.PendingDays != 0 || c.DeliveryGaps != 0 || c.ArkPending || c.ActorUnavailable || c.DailyConflict || c.ArtifactConflict {
			return ErrBillingStatementSourceIncomplete
		}
		var observed []billingReportObservation
		if err := tx.Select("start", "previous", "attempt", "snapshot_at", "evidence_hash").Where("maintenance=? AND start>=? AND start<?", epoch, v.PeriodStart, v.PeriodEndExclusive).Order("start,attempt desc").Find(&observed).Error; err != nil {
			return err
		}
		for _, day := range observed {
			if len(proof.Days) > 0 && proof.Days[len(proof.Days)-1].Day == day.Start {
				continue
			}
			proof.Days = append(proof.Days, billingConfirmationDay{day.Start, day.Previous, day.Attempt, day.SnapshotAt, day.EvidenceHash})
		}
		proof.Seal, err = billingConfirmationSeal(tx, &v, epoch)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &proof, nil
}

// The maintenance row serializes administrative decisions and comparison
// publication. Recheck only Billing metadata here, never rescan sources.
func billingConfirmationSeal(tx *gorm.DB, v *BillingStatementVersion, epoch int64) (string, error) {
	var month BillingStatementMonth
	if err := tx.First(&month, v.MonthId).Error; err != nil {
		return "", err
	}
	var heads []billingReportHead
	if err := tx.Where("start >= ? AND start < ?", v.PeriodStart, v.PeriodEndExclusive).Order("start").Find(&heads).Error; err != nil {
		return "", err
	}
	var observations []billingReportObservation
	if err := tx.Select("start", "attempt", "snapshot_at", "evidence_hash").Where("maintenance = ? AND start >= ? AND start < ?", epoch, v.PeriodStart, v.PeriodEndExclusive).Order("start,attempt").Find(&observations).Error; err != nil {
		return "", err
	}
	var records []BillingStatementArtifact
	if err := tx.Where("version_id = ?", v.ID).Order("id").Find(&records).Error; err != nil {
		return "", err
	}
	var last int64
	if err := tx.Model(&BillingStatementAudit{}).Where("idempotency_key = ?", billingSourceReviewKey(v.UserId, v.PeriodStart)).Select("COALESCE(MAX(id),0)").Scan(&last).Error; err != nil {
		return "", err
	}
	var r BillingStatementRetention
	if err := tx.Where("user_id = ? AND period_start = ?", v.UserId, v.PeriodStart).Take(&r).Error; err != nil {
		return "", err
	}
	var routes []monthArchiveRoute
	if tx.Dialector.Name() == "postgres" {
		var installed bool
		if err := tx.Raw("SELECT to_regclass('public.month_archive_routes') IS NOT NULL").Scan(&installed).Error; err != nil {
			return "", err
		}
		if installed {
			if err := tx.Where("dataset=? OR dataset LIKE ? OR (dataset=? AND month=?)", "logs", "logs.%", "billing", v.PeriodStart).Order("dataset,month").Find(&routes).Error; err != nil {
				return "", err
			}
		}
	}
	raw, err := common.Marshal([]any{routes, month.RowVersion, v, v.DetailProjectionVersion, v.RevMaintenance, v.Dependencies, v.SummaryProjection, v.ChannelProjection, v.Integrity, heads, observations, records, last, r.Status, r.Detail})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw)), nil
}

func (p *billingConfirmationProof) validate(tx *gorm.DB, v *BillingStatementVersion, actor int) error {
	if statementLogFailed(v.UserId, v.PeriodStart) || time.Since(time.Unix(0, p.Check.SnapshotAt)) > 8*time.Minute {
		return ErrBillingStatementSourceIncomplete
	}
	var admins []int
	if err := tx.Model(&User{}).Where("id IN ? AND role >= ? AND status = ?", []int{actor, v.CreatedBy}, common.RoleAdminUser, common.UserStatusEnabled).Pluck("id", &admins).Error; err != nil {
		return err
	}
	if !slices.Contains(admins, actor) || !slices.Contains(admins, v.CreatedBy) {
		return ErrBillingStatementVersionConflict
	}
	var heads []billingReportHead
	if err := lockForUpdate(tx).Select("start").Where("start >= ? AND start < ?", v.PeriodStart, v.PeriodEndExclusive).Order("start").Find(&heads).Error; err != nil {
		return err
	}
	if int64(len(heads))*billingReportDaySeconds != v.PeriodEndExclusive-v.PeriodStart {
		return ErrBillingStatementVersionConflict
	}
	seal, err := billingConfirmationSeal(tx, v, p.Check.Maintenance)
	if err != nil {
		return err
	}
	if seal != p.Seal {
		return ErrBillingStatementVersionConflict
	}
	return nil
}
