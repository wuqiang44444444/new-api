package service

import (
	"context"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// Save evidence only. The regular pending pass owns report writes.
func RecordConsumptionReceipts(ctx context.Context, actor int, f model.ConsumptionFilter, bind *HistoricalUpstreamUsageBindingRequest) (int, int, error) {
	if model.BillingStatementsPaused() {
		return 0, 0, model.ErrBillingStatementMaintenanceActive
	}
	r := model.ScheduledConsumptionReader()
	f.View, f.Group = "upstream", "detail"
	s, err := r.Select(ctx, actor, f, common.GetTimestamp())
	if err != nil {
		return 0, 0, err
	}
	if f.ChannelID <= 0 || f.AddressID <= 0 || f.End-f.Start != 86400 {
		return 0, 0, model.ErrConsumptionScope
	}
	if bind != nil {
		n, err := bindUpstreamCandidates(ctx, f.ChannelID, actor, *bind, func(visit func(model.UpstreamCancellationCandidate) error) error {
			var after int64
			for {
				rows, next, err := r.ReceiptCandidates(ctx, actor, s, after, true)
				if err != nil {
					return err
				}
				for _, row := range rows {
					if err := visit(row); err != nil {
						return err
					}
				}
				if after == next {
					return nil
				}
				after = next
			}
		})
		return n, 0, err
	}
	ch, err := model.GetChannelById(f.ChannelID, true)
	if err != nil {
		return 0, 0, err
	}
	base := model.UpstreamUsageBaseURL(ch.GetBaseURL())
	if base == nil {
		return 0, 0, model.ErrConsumptionScope
	}
	credentials := upstreamUsageCredentials(base, ch)
	result := upstreamSyncResult{Reasons: map[string]int{}}
	var after int64
	for {
		rows, next, err := r.ReceiptCandidates(ctx, actor, s, after, false)
		if err != nil {
			return result.NewlySynced, result.NotFound, err
		}
		if after == next {
			return result.NewlySynced, result.NotFound, nil
		}
		for i, row := range rows {
			cred := credentials[row.Call.Scope]
			if cred.key == "" || !model.UpstreamUsageAddressMatchesReport(base, row.ReportURL) {
				return result.NewlySynced, result.NotFound, model.ErrConsumptionScope
			}
			rows[i].Call.Scope = cred.scope
		}
		if len(rows) > 0 {
			endpoint := *base
			syncUpstreamCancellationCandidates(ctx, ch, &endpoint, credentials, rows, actor, &result)
			if len(result.Reasons) > 0 {
				return result.NewlySynced, result.NotFound, common.NewMessage("Upstream usage query failed")
			}
		}
		after = next
	}
}
