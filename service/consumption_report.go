package service

import (
	"context"
	"crypto/sha256"
	"fmt"
	"math"

	"github.com/QuantumNous/new-api/common"

	"github.com/QuantumNous/new-api/model"
)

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
	out, _, err := r.Read(ctx, actor, selection, model.ConsumptionCursor{Offset: (page - 1) * size}, size, &model.ConsumptionNames{})
	out.Version = current
	return out, err
}
