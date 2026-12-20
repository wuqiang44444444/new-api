package service

import (
	"errors"
	"math"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
)

var ErrConsumptionDisplayUnavailable = errors.New("consumption amount display is unavailable")

type consumptionDisplay struct {
	currency    string
	quotaPerUSD float64
	rate        float64
}

func currentConsumptionDisplay() consumptionDisplay {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	currency := operation_setting.GetQuotaDisplayType()
	rate := operation_setting.GetUsdToCurrencyRate(operation_setting.USDExchangeRate)
	switch currency {
	case operation_setting.QuotaDisplayTypeCNY, operation_setting.QuotaDisplayTypeUSD:
	case operation_setting.QuotaDisplayTypeCustom:
		currency = operation_setting.GetCurrencySymbol()
	default:
		currency, rate = "USD", 1
	}
	return consumptionDisplay{currency, common.QuotaPerUnit, rate}
}

func (d consumptionDisplay) valid() bool {
	return d.currency != "" && d.quotaPerUSD > 0 && !math.IsInf(d.quotaPerUSD, 0) && d.rate > 0 && !math.IsInf(d.rate, 0)
}

func (d consumptionDisplay) project(charge *model.ConsumptionAmounts) {
	if charge == nil || charge.FinalQuota == nil && charge.OriginalQuota == nil && charge.StorageQuota == nil || !d.valid() {
		return
	}
	rate, quotaPerUSD := decimal.NewFromFloat(d.rate), decimal.NewFromFloat(d.quotaPerUSD)
	convert := func(quota *int64) *string {
		if quota == nil {
			return nil
		}
		return common.GetPointer(decimal.NewFromInt(*quota).Mul(rate).DivRound(quotaPerUSD, 8).String())
	}
	charge.Amounts = []model.ConsumptionCurrencyAmount{{
		Currency: d.currency,
		Final:    convert(charge.FinalQuota),
		Original: convert(charge.OriginalQuota),
		Storage:  convert(charge.StorageQuota),
	}}
}
