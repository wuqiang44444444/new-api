package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConsumptionChannelTestCachePeriods(t *testing.T) {
	ctx, db, reader, worker, s := consumptionReaderFixture(t, "sqlite")
	for i, other := range []string{
		`{"admin_info":{"usage_billing_path":"billing-usage-gemini"},"cache_creation_tokens_5m":0,"cache_creation_tokens_1h":0}`,
		`{"admin_info":{"usage_billing_path":"billing-usage-anthropic"},"usage_semantic":"anthropic","cache_creation_tokens":55,"cache_creation_tokens_5m":55,"cache_creation_tokens_1h":0}`,
	} {
		log, _ := consumptionTestLog(t, s.day, i+1, 300)
		log.TokenId, log.TokenName, log.Content = 0, nativeChannelTestMarker, nativeChannelTestMarker
		log.Other = other
		require.NoError(t, db.Create(&log).Error)
	}
	now := s.day + 100000
	require.NoError(t, worker.build(ctx, s.day, now, readConsumptionPage))

	var details []consumptionDetail
	require.NoError(t, db.Where("day = ?", s.day).Order("source_id").Find(&details).Error)
	require.Len(t, details, 2)
	assert.Nil(t, details[0].Upstream.Write5m)
	assert.Equal(t, common.GetPointer(int64(55)), details[1].Upstream.Write5m)
	for _, d := range details {
		assert.Nil(t, d.Upstream.Write1h)
		assert.Nil(t, d.Upstream.Write)
		assert.Zero(t, d.Customer.Calls)
		assert.Nil(t, d.FinalQuota)
	}

	filter := ConsumptionFilter{View: "upstream", Group: "day", Start: s.day, End: s.day + 86400}
	selection, err := reader.Select(ctx, 9, filter, now)
	require.NoError(t, err)
	page, _, err := reader.Read(ctx, 9, selection, ConsumptionCursor{}, 5, &ConsumptionNames{})
	require.NoError(t, err)
	require.Len(t, page.Rows, 1)
	require.NotNil(t, page.Rows[0].Upstream)
	usage := page.Rows[0].Upstream.Usage
	assert.EqualValues(t, 2, usage.Calls)
	assert.Equal(t, "55", usage.Values["write_5m"].String())
	assert.NotContains(t, usage.Values, "write_1h")
	assert.NotContains(t, usage.Values, "write")
}

func TestConsumptionCachePeriodEvidence(t *testing.T) {
	log, _ := consumptionTestLog(t, 1798646400, 1, 300)
	log.Other = `{"admin_info":{"usage_billing_path":"upstream","statement_snapshot":{"billing_mode":"token"}},
		"cache_write_tokens_reported":true,"cache_write_tokens":0,"cache_creation_tokens_5m":0,"cache_creation_tokens_1h":0}`
	zero := common.GetPointer(int64(0))
	sync, err := (consumptionLogRow{Log: log}).fact(3, nil)
	require.NoError(t, err)
	require.NotNil(t, sync)
	assert.Equal(t, zero, sync.Line.Upstream.Write5m)
	assert.Equal(t, zero, sync.Line.Upstream.Write1h)
	assert.Equal(t, zero, sync.Line.Customer.Write5m)
	assert.Equal(t, zero, sync.Line.Usage.CacheWrite1hTokens)

	log.TokenId, log.TokenName, log.Content = 0, nativeChannelTestMarker, nativeChannelTestMarker
	test, err := (consumptionLogRow{Log: log}).fact(0, nil)
	require.NoError(t, err)
	require.NotNil(t, test)
	assert.Equal(t, zero, test.Line.Upstream.Write)
	assert.Nil(t, test.Line.Upstream.Write5m)
	assert.Nil(t, test.Line.Upstream.Write1h)

	log.Other = `{"admin_info":{"usage_billing_path":"upstream"},"cache_creation_tokens_5m":0,"cache_creation_tokens_1h":37,"cache_creation_tokens_12h":9}`
	receipt := &UpstreamUsageReceipt{Cache5m: zero, Cache1h: common.GetPointer(int64(88))}
	withReceipt, err := (consumptionLogRow{Log: log}).fact(0, receipt)
	require.NoError(t, err)
	require.NotNil(t, withReceipt)
	assert.Equal(t, zero, withReceipt.Line.Upstream.Write5m)
	assert.Equal(t, common.GetPointer(int64(37)), withReceipt.Line.Upstream.Write1h)
	assert.Equal(t, common.GetPointer(int64(9)), withReceipt.Line.Upstream.Write12h)
}
