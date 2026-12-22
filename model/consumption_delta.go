package model

import (
	"math"
	"slices"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type consumptionFields int64

const (
	waitSettlement consumptionFields = 1 << 42
	// Bit 43 formerly tracked log delivery.
	waitReceipt consumptionFields = 1 << 44
)

var consumptionMetricNames = [...]string{"input", "output", "read", "write", "write_1h", "write_12h", "image_input", "image_read", "image_output", "audio_input", "audio_read", "audio_output", "write_5m", "write_30m", "reasoning", "images", "token_hours", "seconds_micros", "task_tokens"}

const (
	meterWidth       = len(consumptionMetricNames)
	tokenMetricCount = 12
)

func (m *consumptionMeterSet[T]) tokens() [tokenMetricCount]**T {
	return [tokenMetricCount]**T{&m.Input, &m.Output, &m.Read, &m.Write, &m.Write1h, &m.Write12h, &m.ImageInput, &m.ImageRead, &m.ImageOutput, &m.AudioInput, &m.AudioRead, &m.AudioOutput}
}
func (m *consumptionMeterSet[T]) counts() [7]**int64 {
	return [7]**int64{&m.Write5m, &m.Write30m, &m.Reasoning, &m.Images, &m.TokenHours, &m.SecondsMicros, &m.TaskTokens}
}

var customerCountNames = [...]string{
	"prompt_tokens", "completion_tokens", "cache_read_tokens", "cache_write_tokens",
	"cache_write_1h_tokens", "cache_write_12h_tokens", "image_input_tokens", "image_output_tokens",
	"audio_input_tokens", "audio_output_tokens",
}

func (m *customerUsageCounts) fields() [len(customerCountNames)]**int64 {
	return [len(customerCountNames)]**int64{&m.PromptTokens, &m.CompletionTokens, &m.CacheReadTokens, &m.CacheWriteTokens,
		&m.CacheWrite1hTokens, &m.CacheWrite12hTokens, &m.ImageInputTokens, &m.ImageOutputTokens, &m.AudioInputTokens, &m.AudioOutputTokens}
}

func IsConsumptionBillingComponent(metric string) bool {
	return slices.Contains(consumptionMetricNames[:tokenMetricCount], metric)
}

func CustomerConsumptionMetrics(detail bool) []string {
	names := append([]string{}, customerCountNames[:]...)
	names = append(names, "write_5m", "write_30m", "images", "token_hours", "seconds_micros", "task_tokens")
	if detail {
		names = append(names, consumptionMetricNames[:tokenMetricCount]...)
	}
	return names
}

func recordedTokens(i int64) *billedTokens { return &billedTokens{decimal.NewFromInt(i)} }

// The V2 no-discount convention applies to bills and their subtotals.
func (l consumptionDetail) reportOriginalQuota() *int64 {
	if l.OriginalQuota != nil {
		return l.OriginalQuota
	}
	return l.FinalQuota
}

func (l consumptionDetail) customerRow() bool {
	return l.Customer.Calls > 0 || l.Customer.TokenHours != nil
}
func (l consumptionDetail) upstreamRow() bool {
	return l.Upstream.Calls > 0 || l.Upstream.TokenHours != nil
}

func fillMeters[T int64 | billedTokens](dst *consumptionMeterSet[T], src *consumptionMeterSet[T]) {
	if dst.Calls == 0 {
		dst.Calls = src.Calls
	}
	tokens := src.tokens()
	for i, p := range dst.tokens() {
		if *p == nil {
			*p = *tokens[i]
		}
	}
	counts := src.counts()
	for i, p := range dst.counts() {
		if *p == nil {
			*p = *counts[i]
		}
	}
}

// Only the specific outstanding operation can fill empty columns.
func fillConsumption(old consumptionDetail, f consumptionFact) consumptionDetail {
	next := old
	l := f.Line
	if old.Waiting&waitReceipt != 0 && f.Receipt {
		fillMeters(&next.Upstream, &l.Upstream)
		next.Waiting &^= waitReceipt
		next.ReceiptIncluded = true
	}
	if old.Waiting&waitSettlement != 0 && l.Waiting&waitSettlement == 0 && !f.Receipt {
		if next.FinalQuota == nil {
			next.FinalQuota = l.FinalQuota
		}
		if next.OriginalQuota == nil {
			next.OriginalQuota = l.OriginalQuota
		}
		if next.ChargedImages == nil {
			next.ChargedImages = l.ChargedImages
		}
		fillMeters(&next.Customer, &l.Customer)
		usage := l.Usage.fields()
		for i, dest := range next.Usage.fields() {
			if *dest == nil {
				*dest = *usage[i]
			}
		}
		fillMeters(&next.Upstream, &l.Upstream)
		next.Waiting &^= waitSettlement
	}
	return next
}

func countChange(before, after bool) int64 {
	if before == after {
		return 0
	}
	if after {
		return 1
	}
	return -1
}

func changeTotal(total **int64, before, after *int64) error {
	if before != nil || after == nil {
		return nil
	}
	var n int64
	if *total != nil {
		n = **total
	}
	if *after > 0 && n > math.MaxInt64-*after || *after < 0 && n < math.MinInt64-*after {
		return errConsumptionConflict
	}
	*total = common.GetPointer(n + *after)
	return nil
}

func addMeters[T int64 | billedTokens](total *consumptionMeterSet[T], before, after consumptionMeterSet[T]) error {
	if after.Calls > before.Calls && total.Calls == math.MaxInt64 {
		return errConsumptionConflict
	}
	total.Calls += after.Calls - before.Calls
	old, next := before.tokens(), after.tokens()
	for i, p := range total.tokens() {
		if *old[i] != nil || *next[i] == nil {
			continue
		}
		switch dst := any(p).(type) {
		case **int64:
			if err := changeTotal(dst, nil, any(*next[i]).(*int64)); err != nil {
				return err
			}
		case **billedTokens:
			value := any(*next[i]).(*billedTokens).Decimal
			if *dst != nil {
				value = value.Add((*dst).Decimal)
			}
			*dst = &billedTokens{value}
		}
	}
	a, b := before.counts(), after.counts()
	for i, p := range total.counts() {
		if err := changeTotal(p, *a[i], *b[i]); err != nil {
			return err
		}
	}
	return nil
}

// Count calls with no quantities at all. Absent optional components
// never imply that a particular billing mode should have supplied them.
func (m consumptionMeterSet[T]) callsOnly() bool {
	calls := m.Calls
	m.Calls = 0
	return calls > 0 && m == (consumptionMeterSet[T]{})
}

func (l consumptionDetail) callsOnly() bool {
	return l.Customer.callsOnly() && l.ChargedImages == nil && l.Usage == (customerUsageCounts{})
}

func (d *consumptionDaily) apply(old, next consumptionDetail) error {
	before, after := old.Usage.fields(), next.Usage.fields()
	for i, dest := range d.Usage.fields() {
		if err := changeTotal(dest, *before[i], *after[i]); err != nil {
			return err
		}
	}
	d.CustomerMissingUsage += countChange(old.callsOnly(), next.callsOnly())
	d.UpstreamMissingUsage += countChange(old.Upstream.callsOnly(), next.Upstream.callsOnly())
	d.CustomerRows += countChange(old.customerRow(), next.customerRow())
	d.UpstreamRows += countChange(old.upstreamRow(), next.upstreamRow())
	d.PairedRows += countChange(old.customerRow() && old.upstreamRow(), next.customerRow() && next.upstreamRow())
	d.Pending += countChange(old.Waiting&waitSettlement != 0, next.Waiting&waitSettlement != 0)
	d.UpstreamPending += countChange(old.Waiting&waitReceipt != 0, next.Waiting&waitReceipt != 0)
	if err := addMeters(&d.Customer, old.Customer, next.Customer); err != nil {
		return err
	}
	if err := addMeters(&d.Upstream, old.Upstream, next.Upstream); err != nil {
		return err
	}
	if !next.customerRow() {
		return nil
	}
	if err := changeTotal(&d.ChargedImages, old.ChargedImages, next.ChargedImages); err != nil {
		return err
	}
	d.MissingAmount += countChange(old.customerRow() && old.FinalQuota == nil, next.FinalQuota == nil)
	beforeOriginal, afterOriginal := old.reportOriginalQuota(), next.reportOriginalQuota()
	d.MissingOriginal += countChange(old.customerRow() && beforeOriginal == nil, afterOriginal == nil)
	if err := changeTotal(&d.FinalQuota, old.FinalQuota, next.FinalQuota); err != nil {
		return err
	}
	if beforeOriginal != nil {
		if afterOriginal == nil || d.OriginalQuota == nil {
			return errConsumptionConflict
		}
		if *beforeOriginal == *afterOriginal {
			return nil
		}
		// A pending settlement can replace the no-discount value with an
		// explicitly recorded original. Remove the previous contribution first.
		sum, before := *d.OriginalQuota, *beforeOriginal
		if before > 0 && sum < math.MinInt64+before || before < 0 && sum > math.MaxInt64+before {
			return errConsumptionConflict
		}
		d.OriginalQuota = common.GetPointer(sum - before)
	}
	return changeTotal(&d.OriginalQuota, nil, afterOriginal)
}

// Include zero-valued dimensions (in particular test=false and token_id=0).
func (g consumptionGroup) scope(tx *gorm.DB, day int64) *gorm.DB {
	return tx.Where("day = ? AND user_id = ? AND app_id = ? AND token_id = ? AND channel_id = ? AND model_id = ? AND provider_id = ? AND address_id = ? AND protocol_id = ? AND mode_id = ? AND unit_id = ? AND test = ? AND customer_name_id=? AND token_name_id=?",
		day, g.UserID, g.AppID, g.TokenID, g.ChannelID, g.ModelID, g.ProviderID, g.AddressID, g.ProtocolID, g.ModeID, g.UnitID, g.Test, g.CustomerNameID, g.TokenNameID)
}

func (g consumptionGroup) daily(day int64) consumptionDaily {
	return consumptionDaily{Day: day, UserID: g.UserID, AppID: g.AppID, TokenID: g.TokenID, ChannelID: g.ChannelID, ModelID: g.ModelID, ProviderID: g.ProviderID, AddressID: g.AddressID, ProtocolID: g.ProtocolID, ModeID: g.ModeID, UnitID: g.UnitID, Test: g.Test, CustomerNameID: g.CustomerNameID, TokenNameID: g.TokenNameID}
}
