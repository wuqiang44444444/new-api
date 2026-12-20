package service

import (
	"context"
	"crypto/sha256"
	"fmt"
	"math"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// A coverage token shared by the summary and its detail export. The
// pagination version below still binds the exact group, order and page size.
func consumptionSnapshot(s model.ConsumptionSelection) (string, error) {
	s.Filter.Group = ""
	s.Filter.Order = ""
	s.Filter.Metric = ""
	s.Filter.Asc = false
	raw, err := common.Marshal(s)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw)), nil
}

func ReadConsumptionReport(ctx context.Context, r model.ConsumptionReader, actor int, f model.ConsumptionFilter, now int64, page, size int, version string) (model.ConsumptionPage, error) {
	if page < 1 || size < 1 || size > 1000 || page > math.MaxInt/size {
		return model.ConsumptionPage{}, model.ErrConsumptionScope
	}
	selection, err := r.Select(ctx, actor, f, now)
	if err != nil {
		return model.ConsumptionPage{}, err
	}
	raw, err := common.Marshal([]any{selection, size})
	if err != nil {
		return model.ConsumptionPage{}, err
	}
	current := fmt.Sprintf("%x", sha256.Sum256(raw))
	if page > 1 && current != version {
		return model.ConsumptionPage{}, model.ErrConsumptionChanged
	}
	out, _, err := r.WithCurrentCustomerNames().Read(ctx, actor, selection, model.ConsumptionCursor{Offset: (page - 1) * size}, size, &model.ConsumptionNames{})
	if err == nil {
		out.Snapshot, err = consumptionSnapshot(selection)
	}
	if f.View != "upstream" && err == nil {
		display := currentConsumptionDisplay()
		if !display.valid() {
			return model.ConsumptionPage{}, ErrConsumptionDisplayUnavailable
		}
		for _, row := range out.Rows {
			display.project(row.Charge)
		}
	}
	if f.View == "upstream" {
		for i, row := range out.Rows {
			out.Rows[i] = model.ConsumptionRow{Day: row.Day, Reference: row.Reference, Dispatch: row.Dispatch, Model: row.Model, Upstream: row.Upstream}
		}
		out.Active = nil
	}
	out.Version = current
	return out, err
}
