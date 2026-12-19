package model

import (
	"context"
)

const UsageReportTaskType = "usage_report_day"

type usageReportBatchGateKey struct{}

func usageReportBeforeBatch(ctx context.Context) error {
	if gate, ok := ctx.Value(usageReportBatchGateKey{}).(func(context.Context) error); ok && gate != nil {
		return gate(ctx)
	}
	return ctx.Err()
}
