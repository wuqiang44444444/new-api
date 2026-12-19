package service

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/QuantumNous/new-api/model"
	"github.com/shirou/gopsutil/disk"
)

var (
	errCustomerStatementExportPressure    = errors.New("statement export waiting for resources")
	errCustomerStatementExportPartFull    = errors.New("statement export shard is full")
	errCustomerStatementExportCalibration = errors.New("statement export measuring foreground baseline")
)

var reportArtifactUploads atomic.Int64

const (
	statementExportMinRowsPerSecond = 1_000
	statementExportMaxRowsPerSecond = 16_000
	statementExportMaxPageRows      = 1_000
	statementScopedPartRows         = 100_000
	statementScopedPartBytes        = 32 << 20
	statementExportDiskReserve      = 256 << 20
)

type customerStatementExportPolicy struct {
	beforeBatch func(context.Context) error
	currentRate func() int
	partRows    int
	diskBudget  func(context.Context, string) (int64, error)
}

func newCustomerStatementExportPolicy() customerStatementExportPolicy {
	var speed adaptiveReportRate
	var sample func(context.Context) ([]model.DailyReportDatabaseLoad, error)
	return customerStatementExportPolicy{
		currentRate: func() int { return speed.rate },
		diskBudget: func(ctx context.Context, dir string) (int64, error) {
			usage, err := disk.UsageWithContext(ctx, dir)
			if err != nil {
				return 0, err
			}
			return int64(usage.Free) - statementExportDiskReserve, nil
		},
		beforeBatch: func(ctx context.Context) error {
			if sample == nil {
				var err error
				sample, err = model.DailyReportDatabaseSampler(ctx)
				if err != nil {
					return errCustomerStatementExportPressure
				}
			}
			decision := checkReportAdmission(ctx, sample)
			if decision.calibrating {
				speed.last = decision.at
				return errCustomerStatementExportCalibration
			}
			speed.advance(decision, statementExportMinRowsPerSecond, statementExportMaxRowsPerSecond)
			if decision.pressure == reportPause {
				return errCustomerStatementExportPressure
			}
			return ctx.Err()
		},
	}
}

func (p customerStatementExportPolicy) waitForAdmission(ctx context.Context) error {
	for {
		err := p.beforeBatch(ctx)
		if !errors.Is(err, errCustomerStatementExportCalibration) {
			return err
		}
		if err = waitDailyReportBudget(ctx, reportObservationInterval); err != nil {
			return err
		}
	}
}
