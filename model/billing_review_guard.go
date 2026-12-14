package model

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// A matched review can veto changes to this customer's published facts. It
// cannot authorize a new publication, a confirmation or deletion. The current
// generation is still resolved exclusively through billing_report_heads.
type billingReviewGuard struct {
	Start  int64 `gorm:"primaryKey;autoIncrement:false"`
	UserID int   `gorm:"primaryKey;autoIncrement:false"`
	// OriginalGeneration is the immutable audit identity. ReviewedGeneration
	// pins the most recent byte-equivalent customer projection for cleanup.
	OriginalGeneration string `gorm:"size:32"`
	ReviewedGeneration string `gorm:"size:32;not null;index"`
	SnapshotAt         int64
	EvidenceHash       string `gorm:"size:64;not null"`
	Content            string `gorm:"size:64;not null"`
}

func (user *BillingDayDifference) disputed() bool {
	return user.ArkPending || user.DeliveryGaps != 0 || user.UnreadableReference != 0 || user.MissingSource != 0 || user.Changed != 0 || user.MissingProjection != 0
}

type billingGuardPlan struct {
	start               int64
	existing, additions []billingReviewGuard
}

func prepareBillingReviewGuards(ctx context.Context, db *gorm.DB, next billingReportObservation, report *BillingDayComparison) (*billingGuardPlan, error) {
	if next.Attempt < 2 || (next.Phase != "review" && next.Phase != "retry") || next.Previous == "" || report.Incomplete || report.ConflictingOwners ||
		next.SnapshotAt < time.Unix(next.Start+2*billingReportDaySeconds+dailyReportCloseDelay, 0).UnixNano() {
		return nil, nil
	}
	plan := &billingGuardPlan{start: next.Start}
	if err := usageReportBeforeBatch(ctx); err != nil {
		return nil, err
	}
	if err := executeDailyReportBatch(ctx, func(batch context.Context) error {
		read, cancel := context.WithTimeout(batch, dailyReportBatchTimeout(batch))
		defer cancel()
		return db.WithContext(read).Where("start = ?", next.Start).Order("user_id").Find(&plan.existing).Error
	}); err != nil {
		return nil, err
	}
	known := make(map[int]bool, len(plan.existing))
	for _, guard := range plan.existing {
		if guard.UserID <= 0 || guard.ReviewedGeneration == "" || len(guard.Content) != 64 || len(guard.EvidenceHash) != 64 || guard.SnapshotAt <= 0 {
			return nil, ErrBillingStatementSourceIncomplete
		}
		if _, err := hex.DecodeString(guard.Content); err != nil {
			return nil, ErrBillingStatementSourceIncomplete
		}
		if _, err := hex.DecodeString(guard.EvidenceHash); err != nil {
			return nil, ErrBillingStatementSourceIncomplete
		}
		known[guard.UserID] = true
	}
	// The second read protects customer content outside the snapshot.
	// Keep its database budget without inheriting a snapshot connection.
	if BillingReviewResume(ctx) != nil {
		ctx = withReviewResume(ctx, db, next, &plan)
	}
	ctx = context.WithValue(ctx, billingGuardReadKey{}, report.Rows)
	for id, user := range report.ByUser {
		if id <= 0 || user.disputed() || user.Debits+user.Refunds <= 0 || slices.Contains(report.ChangedUsers, id) {
			continue
		}
		if known[id] {
			if metrics, _ := ctx.Value(comparisonMetricsKey{}).(*BillingComparisonMetrics); metrics != nil {
				metrics.ReusedGuards++
			}
			continue
		}
		content, err := billingCustomerContent(ctx, db, next.Start, next.Previous, id)
		if err != nil {
			return nil, err
		}
		plan.additions = append(plan.additions, billingReviewGuard{Start: next.Start, UserID: id, OriginalGeneration: next.Previous, ReviewedGeneration: next.Previous, SnapshotAt: next.SnapshotAt, EvidenceHash: next.EvidenceHash, Content: content})
	}
	return plan, nil
}

// Compute outside the publication transaction, in stable source order. Include
// authorization, breakdowns and explanations. Randomized ciphertext and
// annotations about the previous rebuild are not customer facts.
func billingCustomerContent(ctx context.Context, db *gorm.DB, start int64, generation string, user int) (string, error) {
	h := sha256.New()
	var row billingReportCustomerDay
	if err := usageReportBeforeBatch(ctx); err != nil {
		return "", err
	}
	err := executeDailyReportBatch(ctx, func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, dailyReportBatchTimeout(ctx))
		defer cancel()
		if err := db.WithContext(ctx).Where("generation = ? AND user_id = ?", generation, user).Take(&row).Error; err != nil {
			return err
		}
		leaves, err := dailyReportPayload(ctx, db, generation, reportBillingCustomerPayload, user, row.Leaves)
		if err != nil {
			return err
		}
		if row.Summary == "" || leaves == "" {
			return ErrBillingStatementSourceIncomplete
		}
		// Both dimensions originate in maps. Their serialized list order
		// can differ across two equivalent builds.
		var details billingReportCustomerDetails
		if err := common.UnmarshalJsonStr(leaves, &details); err != nil {
			return err
		}
		for _, dimension := range []*billingReportCustomerDimension{&details.Key, &details.Channel} {
			if err := sortBillingFacts(dimension.Leaves); err != nil {
				return err
			}
			if err := sortBillingFacts(dimension.Combinations); err != nil {
				return err
			}
		}
		raw, err := common.Marshal([]any{user, row.Summary, details})
		if err != nil {
			return err
		}
		h.Write(raw)
		return nil
	})
	if err != nil {
		return "", err
	}
	limit := dailyReportReadBatchSize(ctx, 256)
	lines := make([]billingReportLine, 0, limit)
	var cursor int64
	for {
		if err := usageReportBeforeBatch(ctx); err != nil {
			return "", err
		}
		clear(lines)
		lines = lines[:0]
		err := executeDailyReportBatch(ctx, func(ctx context.Context) error {
			ctx, cancel := context.WithTimeout(ctx, dailyReportBatchTimeout(ctx))
			defer cancel()
			return billingLinesForDay(db.WithContext(ctx), start).Where("generation = ? AND user_id = ? AND source_id > ?", generation, user, cursor).Order("source_id").Limit(limit).Find(&lines).Error
		})
		if err != nil {
			return "", err
		}
		if metrics, _ := ctx.Value(comparisonMetricsKey{}).(*BillingComparisonMetrics); metrics != nil {
			metrics.GuardBatches++
			metrics.GuardRows += int64(len(lines))
		}
		for _, line := range lines {
			line.Generation, line.PreviousOriginal, line.PreviousOriginalMissing = "", "", false
			if line.RootTaskRef != "" {
				var detail UpstreamBillingDetailItem
				if err := line.setUpstreamTaskID(&detail); err != nil {
					return "", ErrBillingStatementSourceIncomplete
				}
				line.RootTaskRef = detail.UpstreamTaskId
			}
			raw, err := common.Marshal(line)
			if err != nil {
				return "", err
			}
			h.Write(raw)
			cursor = line.SourceID
		}
		if len(lines) < limit {
			break
		}
	}
	if cursor == 0 {
		return "", ErrBillingStatementSourceIncomplete
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// Called only with the expected day head locked. A changed or missing guard
// invalidates the plan, including an otherwise empty retry.
func preserveBillingReviewGuards(tx *gorm.DB, plan *billingGuardPlan) error {
	if plan == nil {
		return nil
	}
	var current []billingReviewGuard
	if err := tx.Where("start = ?", plan.start).Order("user_id").Find(&current).Error; err != nil {
		return err
	}
	if !slices.Equal(current, plan.existing) {
		return errDailyReportSourceChanged
	}
	if len(plan.additions) == 0 {
		return nil
	}
	return tx.CreateInBatches(&plan.additions, 25).Error
}

var errBillingReviewConflict = fmt.Errorf("reviewed customer content changed: %w", errDailyReportCoverageDecreased)

func checkBillingReviewGuards(ctx context.Context, db *gorm.DB, stage dailyReportStage) ([]billingReviewGuard, error) {
	var guards []billingReviewGuard
	if err := db.WithContext(ctx).Where("start = ?", stage.Start).Order("user_id").Find(&guards).Error; err != nil {
		return nil, err
	}
	for _, guard := range guards {
		if stage.Previous == "" || stage.Incomplete || stage.HistoricalSource != "" {
			return nil, errBillingReviewConflict
		}
		content, err := billingCustomerContent(ctx, db, stage.Start, stage.Generation, guard.UserID)
		if errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, ErrBillingStatementSourceIncomplete) {
			return nil, errBillingReviewConflict
		}
		if err != nil {
			return nil, err
		}
		if guard.Content != content {
			return nil, errBillingReviewConflict
		}
	}
	return guards, nil
}

func sortBillingFacts[T any](items []T) error {
	type keyed struct {
		value T
		key   []byte
	}
	entries := make([]keyed, len(items))
	for i, item := range items {
		raw, err := common.Marshal(item)
		if err != nil {
			return err
		}
		entries[i] = keyed{item, raw}
	}
	slices.SortFunc(entries, func(a, b keyed) int { return bytes.Compare(a.key, b.key) })
	for i, entry := range entries {
		items[i] = entry.value
	}
	return nil
}
