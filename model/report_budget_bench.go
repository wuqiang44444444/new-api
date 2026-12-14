//go:build reportbench && !yuan_gateway_local_dev

package model

import (
	"context"
	"time"
)

// Only the isolated, empty benchmark DB is eligible. Use the same system audit
// and day selection as the scheduler, including the 03:00 Shanghai boundary.
func BenchmarkComparisonDay(now time.Time) int64 {
	latest, _ := nextBillingObservation(now, nil)
	return latest.Start - billingReportDaySeconds
}

func BenchmarkComparisonSetup(ctx context.Context) error {
	PauseBillingStatements()
	now := time.Now()
	if _, err := recordStatementPause(ctx, DB, now.Unix()); err != nil {
		return err
	}
	lock := SystemTaskLock{Type: BillingComparisonTaskType, TaskID: "compare", LockedBy: "runner", LockedUntil: now.Add(30 * time.Minute).Unix()}
	return DB.Create(&lock).Error
}

func BenchmarkComparisonLimit(ctx context.Context, limit int) context.Context {
	return context.WithValue(ctx, comparisonLimitKey{}, limit)
}

func BenchmarkArchiveSetup(ctx context.Context, day int64) error {
	if err := DB.AutoMigrate(&monthArchiveRoute{}); err != nil {
		return err
	}
	end := time.Unix(day, 0).In(UsageAnalyticsZone()).AddDate(0, 1, 0).Unix()
	for d := day + 86400; d < end; d += 86400 {
		g := billingReportGeneration{ID: time.Unix(d, 0).Format("2006-01-02"), Start: d, Published: true}
		if err := DB.Create(&g).Error; err != nil {
			return err
		}
		if err := DB.Create(&billingReportHead{Start: d, Generation: g.ID}).Error; err != nil {
			return err
		}
	}
	return nil
}
func BenchmarkArchiveRound(ctx context.Context, day int64, dataset string) error {
	db := usageReportMainDB(ctx)
	for _, state := range []string{"detached", "released"} {
		if err := advanceArchiveMonth(ctx, db, MonthArchivePath(), day, dataset, true); err != nil {
			return err
		}
		var r monthArchiveRoute
		if err := db.Where("month=? AND dataset=? AND state=?", day, dataset, state).Take(&r).Error; err != nil {
			return err
		}
		if r.Events != 145665 || r.Debits != 14566500 {
			return errArchiveIntegrity
		}
	}
	return nil
}

func BenchmarkBillingGuardRead(ctx context.Context, rows int64) context.Context {
	return context.WithValue(WithLowPriorityDailyReport(ctx), billingGuardReadKey{}, rows)
}
