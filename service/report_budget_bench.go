//go:build reportbench && !yuan_gateway_local_dev

package service

import (
	"context"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// Run the real admission sampler, execution lease and comparison on a separate
// report pool. The fixture owns both databases and does not publish a report.
func BenchmarkBillingComparison(ctx context.Context, started func()) (model.BillingComparisonOutcome, error) {
	return BenchmarkBillingDay(ctx, 0, started)
}

// A nonzero day exercises the same candidate comparison and final coverage
// checks as the scheduled publisher, without manufacturing review evidence.
func BenchmarkBillingDay(ctx context.Context, day int64, started func()) (model.BillingComparisonOutcome, error) {
	source, closeSource, err := model.OpenUsageReportSource(ctx)
	if err != nil {
		return "", err
	}
	defer closeSource()
	b, err := newDailyReportBudget(source)
	if err != nil {
		return "", err
	}
	defer b.finish()
	work := model.WithLowPriorityDailyReport(b.withWorkerContext(source))
	if err = b.gate(work); err != nil {
		return "", err
	}
	var once sync.Once
	if day != 0 {
		work, err = model.WithDailyReportLogBoundary(model.WithScheduledReportRechecks(model.StageDailyReport(work)))
		if err != nil {
			return "", err
		}
		if err = model.BuildBillingReportDay(work, day, "build", "runner", b.gate, func(l *model.Log, row *model.CustomerExportRow) {
			once.Do(started)
			BenchmarkBillingExplanation(l, row)
		}); err != nil {
			return "", err
		}
		scopes := []model.DailyReportScope{{Start: day, Kind: model.DailyReportBilling}}
		if err = b.gate(work); err != nil {
			return "", err
		}
		publication := context.WithValue(work, dailyReportResumableWorkKey{}, true)
		if err = model.PublishScheduledDailyReport(publication, scopes, "build", "runner", day, nil); err != nil {
			return "", err
		}
		return model.ComparisonSaved, nil
	}
	return model.RunBillingComparison(work, "compare", "runner", func(l *model.Log, row *model.CustomerExportRow, unit float64) {
		once.Do(started)
		attachCustomerExportBillingExplanation(l, row, unit)
	})
}

func BenchmarkBillingExplanation(l *model.Log, row *model.CustomerExportRow) {
	attachCustomerExportBillingExplanation(l, row, common.QuotaPerUnit)
}

func BenchmarkLogMonthPrebuild(ctx context.Context, now time.Time) (model.LogMonthCoverage, error) {
	return prebuildLogMonths(ctx, now)
}

func BenchmarkBillingMigration(ctx context.Context, progress func(string, any)) error {
	source, closeSource, err := model.OpenUsageReportSource(ctx)
	if err != nil {
		return err
	}
	defer closeSource()
	b, err := newDailyReportBudget(source)
	if err != nil {
		return err
	}
	defer b.finish()
	return ensureScheduledBillingMonths(source, b, "compare", "runner", progress)
}

func BenchmarkMonthArchive(ctx context.Context, day int64, dataset string) error {
	source, closeSource, err := model.OpenUsageReportSource(ctx)
	if err != nil {
		return err
	}
	defer closeSource()
	b, err := newDailyReportBudget(source)
	if err != nil {
		return err
	}
	defer b.finish()
	work, err := monthMaintenanceBudget(source, b)
	if err != nil {
		return err
	}
	return model.BenchmarkArchiveRound(work, day, dataset)
}
