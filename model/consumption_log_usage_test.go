package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConsumptionRequestUsageAcrossPages(t *testing.T) {
	ctx, db, reader, worker, s := consumptionReaderFixture(t, "parallel")
	now := s.day + 100000
	// Two requests in the same group and second, separated by a page boundary.
	requests := []struct{ input, output int }{{258, 13276}, {251, 9312}}
	for i, usage := range requests {
		log, _ := consumptionTestLog(t, s.day, i+1, 3003)
		log.PromptTokens, log.CompletionTokens = usage.input, usage.output
		log.Other = `{"billing_mode":"tiered_expr","billing_unit":"request","image_count":1,"cache_tokens":0,
			"admin_info":{"usage_billing_path":"upstream","statement_snapshot":{"billing_mode":"token"}}}`
		require.NoError(t, db.Create(&log).Error)
	}

	head := consumptionDay{Day: s.day, Source: consumptionLogs}
	first, err := readConsumptionPage(ctx, head, 1)
	require.NoError(t, err)
	require.Len(t, first.Rows, 1)
	_, err = worker.publishPage(ctx, head, first, now)
	require.NoError(t, err)
	// Resume from the persisted cursor, without passing the first page to the worker.
	require.NoError(t, worker.build(ctx, s.day, now, readConsumptionPage))

	var details []consumptionDetail
	require.NoError(t, db.Where("day = ?", s.day).Order("source_id").Find(&details).Error)
	require.Len(t, details, 2)
	for i, d := range details {
		assert.Nil(t, d.Usage.PromptTokens)
		assert.Nil(t, d.Usage.CompletionTokens)
		assert.Nil(t, d.Usage.CacheReadTokens)
		assert.Nil(t, d.ChargedImages)
		assert.Equal(t, testQuota(3003), d.FinalQuota)
		assert.Equal(t, common.GetPointer(int64(requests[i].output)), d.Upstream.Output)
	}

	filter := ConsumptionFilter{View: "self", Group: "day", Start: s.day, End: s.day + 86400}
	selection, err := reader.Select(ctx, 7, filter, now)
	require.NoError(t, err)
	page, _, err := reader.Read(ctx, 7, selection, ConsumptionCursor{}, 5, &ConsumptionNames{})
	require.NoError(t, err)
	require.Len(t, page.Rows, 1)
	row := page.Rows[0]
	require.NotNil(t, row.Usage)
	require.NotNil(t, row.Charge)
	assert.EqualValues(t, 2, row.Usage.Calls)
	assert.EqualValues(t, 2, row.Usage.MissingUsage)
	assert.Empty(t, row.Usage.Values)
	assert.Equal(t, testQuota(6006), row.Charge.FinalQuota)
}
