package model

import (
	"context"
	"slices"
	"time"

	"gorm.io/gorm"
)

type billingReviewResumeKey struct{}

// BillingReviewResume is installed only after the source snapshot closes.
// The worker calls it once per recovery, outside the execution slot.
func BillingReviewResume(ctx context.Context) func(context.Context) error {
	check, _ := ctx.Value(billingReviewResumeKey{}).(func(context.Context) error)
	return check
}

func checkReviewHead(db *gorm.DB, next billingReportObservation, head billingReportHead) error {
	if head.Generation != next.Previous {
		return errDailyReportSourceChanged
	}
	if next.Attempt < 2 || head.Generation == "" {
		return nil
	}
	if max(head.AsOf, head.CheckedAt) < next.Start+2*billingReportDaySeconds+dailyReportCloseDelay {
		return errDailyReportSourceChanged
	}
	var pending int64
	if err := db.Model(&billingReportRebuild{}).Where("start = ?", next.Start).Count(&pending).Error; err != nil {
		return err
	}
	if pending != 0 {
		return errDailyReportSourceChanged
	}
	if err := db.Model(&dailyReportRetry{}).Where("start=? AND kind=? AND release_version=?", next.Start, DailyReportBilling, billingReportReleaseVersion).Count(&pending).Error; err != nil {
		return err
	}
	if pending > 0 {
		return errDailyReportSourceChanged
	}
	if err := db.Model(&dailyReportStage{}).Where("start = ? AND kind = ?", next.Start, DailyReportBilling).Count(&pending).Error; err != nil {
		return err
	}
	if pending != 0 {
		return errDailyReportSourceChanged
	}
	return nil
}

func withReviewResume(ctx context.Context, db *gorm.DB, next billingReportObservation, plan **billingGuardPlan) context.Context {
	return context.WithValue(ctx, billingReviewResumeKey{}, func(ctx context.Context) error {
		read, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		q := db.WithContext(read)
		var head billingReportHead
		if err := q.Where("start = ?", next.Start).Limit(1).Find(&head).Error; err != nil {
			return err
		}
		if err := checkReviewHead(q, next, head); err != nil {
			return err
		}
		if *plan == nil {
			return nil
		}
		var current []billingReviewGuard
		if err := q.Where("start = ?", next.Start).Order("user_id").Find(&current).Error; err != nil {
			return err
		}
		if !slices.Equal(current, (*plan).existing) {
			return errDailyReportSourceChanged
		}
		return nil
	})
}

const comparisonSnapshotLimit = 8 * time.Minute

type comparisonAdmissionKey struct{}

// WithComparisonAdmission lets the worker sample pressure before a large
// immutable baseline is compared. No transaction is open during sampling.
func WithComparisonAdmission(ctx context.Context, admit func(context.Context, int64, time.Duration) error) context.Context {
	return context.WithValue(ctx, comparisonAdmissionKey{}, admit)
}

func admitReportComparison(ctx context.Context, start int64) error {
	admit, ok := ctx.Value(comparisonAdmissionKey{}).(func(context.Context, int64, time.Duration) error)
	if !ok || !lowPriorityDailyReport(ctx) {
		return nil
	}
	probe, cancel := context.WithTimeout(ctx, dailyReportBatchTimeout(ctx))
	var previous billingReportGeneration
	err := usageReportMainDB(ctx).WithContext(probe).Table("billing_report_heads h").Select("g.*").Joins("JOIN billing_report_generations g ON h.generation=g.id AND h.start=g.start").Where("h.start=?", start).Limit(1).Scan(&previous).Error
	cancel()
	if err != nil || previous.Rows <= 0 {
		return err
	}
	size := int64(dailyReportReadBatchSize(ctx, 500))
	return admit(ctx, 2*((previous.Rows-1)/size+1), comparisonSnapshotLimit)
}
