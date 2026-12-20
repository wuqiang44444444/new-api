package model

import (
	"fmt"
	"os"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConsumptionRecordedSummary(t *testing.T) {
	ctx, _, r, w, s := consumptionReaderFixture(t, "parallel")
	var facts []consumptionFact
	for i := 1; i <= 35; i++ {
		l, _ := consumptionTestLog(t, s.day, i, 10)
		l.PromptTokens, l.CompletionTokens = 380, 460
		if i == 35 {
			l.PromptTokens, l.CompletionTokens = 513, 616
		}
		cache, write := 0, 0
		if i == 1 {
			cache, write = 5120, 2048
		}
		l.Other = fmt.Sprintf(`{"billing_mode":"tiered_expr","billing_unit":"token","cache_tokens":%d,"cache_write_tokens":%d,"cache_creation_tokens_1h":%d,"admin_info":{"statement_snapshot":{"billing_mode":"token"}}}`, cache, write, write)
		f, err := (consumptionLogRow{Log: l}).fact(3, nil)
		require.NoError(t, err)
		require.NotNil(t, f)
		assert.Empty(t, f.Unit)
		facts = append(facts, *f)
	}
	publishConsumptionDay(t, ctx, w, s, facts...)
	for _, tc := range []struct{ group, metric, dispatch string }{
		{"total", "", ""}, {"day", "", ""}, {"model", "cache_write_1h_tokens", ""}, {"key", "prompt_tokens", "regular"}, {"total", "", "regular"},
		{"model", "calls", ""}, {"key", "calls", "regular"},
	} {
		filter := ConsumptionFilter{Start: s.day, End: s.day + 86400, Group: tc.group, View: "self", Metric: tc.metric, Dispatch: tc.dispatch, Model: "model"}
		selection, err := r.Select(ctx, 7, filter, s.day+100000)
		require.NoError(t, err)
		page, _, err := r.Read(ctx, 7, selection, ConsumptionCursor{}, 10, &ConsumptionNames{})
		require.NoError(t, err)
		require.Len(t, page.Rows, 1)
		row := page.Rows[0]
		if tc.group == "total" || tc.group == "model" {
			assert.Equal(t, "token", row.Mode)
			assert.Empty(t, row.Unit)
		}
		if tc.metric == "" || tc.metric == "calls" {
			assert.EqualValues(t, 35, row.Usage.Calls)
		}
		assert.Zero(t, row.Usage.MissingUsage)
		assert.Empty(t, row.Charge.Amounts)
		for key, want := range map[string]string{"prompt_tokens": "13433", "completion_tokens": "16256", "cache_read_tokens": "5120", "cache_write_tokens": "2048", "cache_write_1h_tokens": "2048"} {
			if tc.metric == "" || tc.metric == "calls" || key == tc.metric {
				assert.Equal(t, want, row.Usage.Values[key].String(), key)
			}
		}
		assert.NotContains(t, row.Usage.Values, "input")
	}
}

func TestConsumptionSummaryAndBillingAreIndependent(t *testing.T) {
	l, _ := consumptionTestLog(t, 1798646400, 1, 80)
	l.PromptTokens, l.CompletionTokens = 1547, 2223
	l.Other = `{"cache_tokens":0,"cache_read_tokens_reported":false,"billing_tokens":{"p":779,"img":768,"img_o":2223},"admin_info":{"statement_snapshot":{"billing_mode":"token"},"image_billing_input_tokens":768,"usage_billing_path":"upstream"}}`
	f, err := (consumptionLogRow{Log: l}).fact(3, nil)
	require.NoError(t, err)
	assert.Equal(t, common.GetPointer(int64(1547)), f.Line.Usage.PromptTokens)
	assert.Equal(t, common.GetPointer(int64(768)), f.Line.Usage.ImageInputTokens)
	assert.Nil(t, f.Line.Usage.ImageOutputTokens)
	assert.Equal(t, common.GetPointer(int64(0)), f.Line.Usage.CacheReadTokens)
	assert.Nil(t, f.Line.Upstream.Read)
	require.NotNil(t, f.Line.Customer.Input)
	assert.Equal(t, "779", f.Line.Customer.Input.String())
	for _, other := range []string{
		`{"billing_tokens":{"p":3},"admin_info":{"statement_snapshot":{"billing_mode":"per_call"}}}`,
		`{"billing_unit":"request","billing_tokens":{"p":3},"admin_info":{"statement_snapshot":{"billing_mode":"token"}}}`,
		`{"billing_usage_status":"unverified","billing_tokens":{"p":3},"admin_info":{"statement_snapshot":{"billing_mode":"token"}}}`,
		`{"billing_unit":"token","request_rules":null,"billing_tokens":null}`,
	} {
		l.Other = other
		f, err = (consumptionLogRow{Log: l}).fact(3, nil)
		require.NoError(t, err)
		assert.Nil(t, f.Line.Customer.Input)
		assert.Nil(t, f.Line.Usage.PromptTokens)
		assert.EqualValues(t, 1, f.Line.Customer.Calls)
	}
}

func TestConsumptionVideoAdjustmentMode(t *testing.T) {
	ctx, db, _, s := consumptionDayFixture(t, "parallel")
	var records []consumptionTaskRow
	for i, tc := range []struct {
		mode     string
		kind     int
		reported bool
		amount   int
		keep     bool
	}{
		{"token", LogTypeRefund, true, 38830, true}, {"token", LogTypeConsume, true, 0, true},
		{"duration_and_count", LogTypeRefund, true, 364546, false}, {"per_call", LogTypeConsume, true, 31, false},
		{"token", LogTypeConsume, false, 12, false}, {"token", LogTypeConsume, true, 13, false},
		{"token", LogTypeConsume, true, 14, false},
	} {
		id := i + 1
		records = append(records, consumptionTaskRow{ID: int64(id), UserId: 7, AppID: 3, Status: TaskStatusSuccess, FinishTime: s.day + 100, Quota: 55, BillingState: TaskBillingStateSettled,
			PrivateData: []byte(fmt.Sprintf(`{"token_id":5,"video_upstream_protocol":"video","async_billing":{"actual_tokens":%d,"actual_usage_reported":%t,"official_usage":{"output_seconds":7},"calculation_source":"settlement","calculation":{}}}`, tc.amount, tc.reported))})
		log := Log{UserId: 7, TokenId: 5, Type: tc.kind, CreatedAt: s.day + 101, RequestId: fmt.Sprintf("task-billing:%d:adjustment", id),
			Other: fmt.Sprintf(`{"task_billing_event":"adjustment","admin_info":{"statement_snapshot":{"billing_mode":"%s"}}}`, tc.mode)}
		if id == 6 {
			log.TokenId = 55
		}
		if id == 7 {
			log.RequestId = "task-billing:7:create"
		}
		require.NoError(t, db.Create(&log).Error)
		var p consumptionPage
		require.NoError(t, readConsumptionTasks(ctx, consumptionDay{Day: s.day, Source: consumptionTasks}, records, &p))
		require.Len(t, p.Rows, id)
		f := p.Rows[i]
		assert.Empty(t, f.Unit)
		assert.Nil(t, f.Line.Customer.SecondsMicros)
		assert.Equal(t, testQuota(55), f.Line.FinalQuota)
		if tc.keep {
			assert.Equal(t, common.GetPointer(int64(tc.amount)), f.Line.Customer.TaskTokens)
		} else {
			assert.Nil(t, f.Line.Customer.TaskTokens)
		}
	}
}

func TestConsumptionMeterUpgrade(t *testing.T) {
	t.Setenv("TEST_BILLING_REPORT_DSN", os.Getenv("TEST_CONSUMPTION_CONCURRENCY_DSN"))
	db := consumptionFixture(t)
	tables, err := db.Migrator().GetTables()
	require.NoError(t, err)
	require.Empty(t, tables)
	day := int64(1798646400)
	require.NoError(t, prepareConsumptionSchema(db, day, day+86400, true))
	require.NoError(t, db.Create(&consumptionDaily{Day: day, UserID: 8, CustomerRows: 3}).Error)
	for _, sql := range []string{
		"ALTER TABLE consumption_daily DROP COLUMN final_quota",
		"ALTER TABLE consumption_daily DROP COLUMN original_quota",
		"ALTER TABLE consumption_daily DROP COLUMN storage_quota",
		"ALTER TABLE consumption_details DROP COLUMN final_quota",
		"ALTER TABLE consumption_details DROP COLUMN original_quota",
		"ALTER TABLE consumption_daily DROP COLUMN customer_cache_write_1h_tokens",
		"ALTER TABLE consumption_details DROP COLUMN customer_prompt_tokens",
	} {
		require.NoError(t, db.Exec(sql).Error)
	}
	require.ErrorIs(t, prepareConsumptionLayout(db, day, day, true, false), errConsumptionPartition)
	for range 2 {
		require.NoError(t, prepareConsumptionSchema(db, day, day+86400, true))
	}
	var d consumptionDaily
	require.NoError(t, db.Take(&d).Error)
	assert.True(t, db.Migrator().HasColumn("consumption_daily", "storage_quota"))
	assert.True(t, db.Migrator().HasColumn("consumption_daily", "original_quota"))
	assert.True(t, db.Migrator().HasColumn("consumption_daily", "final_quota"))
	assert.True(t, db.Migrator().HasColumn("consumption_details", "final_quota"))
	assert.True(t, db.Migrator().HasColumn("consumption_details", "original_quota"))
	assert.Nil(t, d.Usage.CacheWrite1hTokens)
	assert.Nil(t, d.FinalQuota)
	assert.Nil(t, d.OriginalQuota)
	assert.Nil(t, d.StorageQuota)
	require.NoError(t, db.Create(&consumptionDetail{Day: day, IdentityID: 1, Usage: customerUsageCounts{PromptTokens: common.GetPointer(int64(0))}}).Error)
	var detail consumptionDetail
	require.NoError(t, db.Take(&detail).Error)
	assert.Equal(t, common.GetPointer(int64(0)), detail.Usage.PromptTokens)
}

func TestConsumptionNullSummary(t *testing.T) {
	ctx, db, _, s := consumptionDayFixture(t, "parallel")
	l, _ := consumptionTestLog(t, s.day, 1, 1)
	l.Other = `{"admin_info":{"usage_billing_path":"upstream","statement_snapshot":{"billing_mode":"token"}}}`
	require.NoError(t, db.Create(&l).Error)
	require.NoError(t, db.Model(&l).Updates(map[string]any{"prompt_tokens": nil, "completion_tokens": 0}).Error)
	page, err := readConsumptionPage(ctx, consumptionDay{Day: s.day, Source: consumptionLogs}, 10)
	require.NoError(t, err)
	require.Len(t, page.Rows, 1)
	assert.Nil(t, page.Rows[0].Line.Usage.PromptTokens)
	assert.Equal(t, common.GetPointer(int64(0)), page.Rows[0].Line.Usage.CompletionTokens)
	assert.Equal(t, common.GetPointer(int64(0)), page.Rows[0].Line.Upstream.Output)
	require.NoError(t, db.Model(&l).Update("completion_tokens", nil).Error)
	page, err = readConsumptionPage(ctx, consumptionDay{Day: s.day, Source: consumptionLogs}, 10)
	require.NoError(t, err)
	require.Len(t, page.Rows, 1)
	assert.Nil(t, page.Rows[0].Line.Upstream.Output)
	rows, err := readConsumptionLogPage(ctx, db, s.day, s.day+86400, logPageCursor{}, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	receipt := UpstreamUsageReceipt{}
	receipt.Usage.OutputTokens = 19
	fact, err := rows[0].fact(l.TokenId, &receipt)
	require.NoError(t, err)
	require.NotNil(t, fact)
	assert.Equal(t, common.GetPointer(int64(19)), fact.Line.Upstream.Output)
}

func TestConsumptionBatchContract(t *testing.T) {
	for _, tc := range []struct {
		snapshot, calculation BillingText
		keep                  bool
	}{
		{`{"adapter_version":"azure_batch_v1"}`, `{}`, true},
		{`{"adapter_version":"azure_batch_v1"}`, `{"billing_unit":"request"}`, false},
		{`{"adapter_version":"azure_batch_v1"}`, `{"billing_unit":42}`, false},
		{`{"adapter_version":"azure_batch_v1"}`, `{"billing_unit":null}`, false},
		{`{"adapter_version":"azure_batch_v1"}`, `{"steps":false,"image_count":"bad"}`, true},
		{`{}`, `{}`, false},
		{`{}`, `{"billing_unit":"token"}`, true},
	} {
		var p consumptionPage
		p.batch(consumptionDay{}, BatchJob{Id: "a", SettleState: BatchSettleSettled, FrozenSnapshot: tc.snapshot}, []consumptionBatchRow{{BatchJobLine: BatchJobLine{Id: 1, CustomId: "line", Status: "completed", Calculation: tc.calculation, InputTokens: 42, OutputTokens: 11, CachedTokens: 2, FinalQuota: 7}}})
		require.Len(t, p.Rows, 1)
		l := p.Rows[0].Line
		assert.Equal(t, testQuota(7), l.FinalQuota)
		assert.Equal(t, common.GetPointer(int64(42)), l.Upstream.Input)
		assert.Equal(t, tc.keep, l.Usage.PromptTokens != nil)
		assert.Equal(t, tc.keep, l.Usage.CompletionTokens != nil)
		assert.Equal(t, tc.keep, l.Usage.CacheReadTokens != nil)
		assert.Equal(t, tc.keep, l.Customer.Output != nil)
	}
}

func TestConsumptionImageAndAudioCounts(t *testing.T) {
	ctx, _, _, s := consumptionDayFixture(t, "parallel")
	row := consumptionTaskRow{ID: 1, UserId: 7, AppID: 5, Status: TaskStatusSuccess, FinishTime: s.day + 20, BillingState: TaskBillingStateSettled, Quota: 12, PrivateData: []byte(`{
 "billing_context":{"settlement_calculation":{"billing_unit":"token"}},
 "image_task":{"image_count":2,"input_token_usage":{"image_input":0,"image_output":301},
 "usage":{"prompt_tokens":15,"completion_tokens":"invalid","cache_read_tokens_reported":true,
 "prompt_tokens_details":{"cached_tokens":0,"cached_creation_tokens":44,"cache_write_tokens":11,
 "cache_write_tokens_details":{"ttl_30m_tokens":8,"ttl_12h_tokens":3}}}}}`)}
	var page consumptionPage
	require.NoError(t, readConsumptionTasks(ctx, consumptionDay{Day: s.day, Source: consumptionTasks}, []consumptionTaskRow{row}, &page))
	require.Len(t, page.Rows, 1)
	line := page.Rows[0].Line
	assert.Equal(t, common.GetPointer(int64(15)), line.Usage.PromptTokens)
	assert.Nil(t, line.Usage.CompletionTokens)
	assert.Nil(t, line.Customer.Output)
	assert.Equal(t, common.GetPointer(int64(0)), line.Usage.ImageInputTokens)
	assert.Equal(t, common.GetPointer(int64(301)), line.Usage.ImageOutputTokens)
	assert.Equal(t, common.GetPointer(int64(0)), line.Usage.CacheReadTokens)
	assert.Nil(t, line.Usage.CacheWriteTokens)
	assert.Equal(t, common.GetPointer(int64(8)), line.Customer.Write30m)
	assert.Equal(t, common.GetPointer(int64(3)), line.Usage.CacheWrite12hTokens)
	assert.Equal(t, testQuota(12), line.FinalQuota)

	l, _ := consumptionTestLog(t, s.day, 2, 4)
	l.Other = `{"ws":true,"audio_input":6,"audio_output":0,"audio_input_token_count":57,"cache_tokens":0,"admin_info":{"statement_snapshot":{"billing_mode":"token"}}}`
	f, err := (consumptionLogRow{Log: l}).fact(5, nil)
	require.NoError(t, err)
	require.NotNil(t, f)
	assert.Nil(t, f.Line.Usage.CacheReadTokens)
	assert.Equal(t, common.GetPointer(int64(6)), f.Line.Usage.AudioInputTokens)
	assert.Equal(t, common.GetPointer(int64(0)), f.Line.Usage.AudioOutputTokens)
	assert.Nil(t, f.Line.Customer.AudioInput)
}

func TestConsumptionSessionAndStorage(t *testing.T) {
	ctx, db, r, w, s := consumptionReaderFixture(t, "parallel")
	cache := ArkPrefixCache{ID: "session", UserID: 7, TokenID: 3, Model: "m", InputTokens: 1547, InferenceQuota: 33, InferenceSettledAt: s.day + 60, InferenceLog: `{"admin_info":{"statement_original_quota":40,"statement_snapshot":{"billing_mode":"token"}},"billing_tokens":{"p":779}}`, StorageExpr: "saved"}
	require.NoError(t, db.Create(&cache).Error)
	for i, quota := range []int{14, 0} {
		require.NoError(t, db.Create(&ArkPrefixCacheHour{CacheID: cache.ID, Evidence: fmt.Sprintf("hour-%d", i), HourStart: s.day + int64(i)*3600, Tokens: 20, Quota: quota, SettledAt: s.day + 8000}).Error)
	}
	require.NoError(t, w.build(ctx, s.day, s.day+100000, readConsumptionPage))
	for _, dispatch := range []string{"", "regular"} {
		filter := ConsumptionFilter{Start: s.day, End: s.day + 86400, Group: "total", View: "self", Model: "m", Dispatch: dispatch}
		selection, err := r.Select(ctx, 7, filter, s.day+100000)
		require.NoError(t, err)
		page, _, err := r.Read(ctx, 7, selection, ConsumptionCursor{}, 10, &ConsumptionNames{})
		require.NoError(t, err)
		require.Len(t, page.Rows, 1)
		row := page.Rows[0]
		assert.EqualValues(t, 1, row.Usage.Calls)
		assert.Equal(t, "1547", row.Usage.Values["prompt_tokens"].String())
		assert.Equal(t, "779", row.Usage.Values["input"].String())
		if dispatch == "" {
			assert.Equal(t, "40", row.Usage.Values["token_hours"].String())
			assert.Equal(t, testQuota(47), row.Charge.FinalQuota)
			assert.Equal(t, testQuota(54), row.Charge.OriginalQuota)
			assert.Equal(t, testQuota(14), row.Charge.StorageQuota)
		} else {
			assert.NotContains(t, row.Usage.Values, "token_hours")
			assert.Equal(t, testQuota(33), row.Charge.FinalQuota)
			assert.Equal(t, testQuota(40), row.Charge.OriginalQuota)
			assert.Nil(t, row.Charge.StorageQuota)
		}
	}
}

func TestConsumptionVideoSettlementFields(t *testing.T) {
	ctx, db, _, s := consumptionDayFixture(t, "parallel")
	for i, tc := range []struct {
		calculation, unit        string
		original, images, tokens *int64
	}{
		{`{"billing_unit":"request","steps":42,"image_count":2,"original_quota":71}`, "request", common.GetPointer[int64](71), common.GetPointer[int64](2), nil},
		{`{"billing_unit":"token","nodes":false,"original_quota":"bad","image_count":0}`, "token", nil, common.GetPointer[int64](0), common.GetPointer[int64](88)},
		{`{"billing_unit":{},"original_quota":0,"image_count":2}`, "", common.GetPointer[int64](0), common.GetPointer[int64](2), nil},
		{`{"billing_unit":null}`, "", nil, nil, nil},
		{`[]`, "", nil, nil, nil},
		{`{"steps":false,"image_count":"bad","original_quota":71}`, "", common.GetPointer[int64](71), nil, common.GetPointer[int64](88)},
	} {
		id := int64(i + 1)
		row := consumptionTaskRow{ID: id, UserId: 7, AppID: 3, Status: TaskStatusSuccess, FinishTime: s.day + 10, BillingState: TaskBillingStateSettled, Quota: 50,
			PrivateData: []byte(fmt.Sprintf(`{"token_id":5,"video_upstream_protocol":"video","billing_context":{"settlement_calculation":{"billing_unit":"token","original_quota":99}},"async_billing":{"actual_usage_reported":true,"actual_tokens":88,"calculation_source":"settlement","calculation":%s}}`, tc.calculation))}
		log := Log{UserId: 7, TokenId: 5, Type: LogTypeRefund, CreatedAt: s.day + 10, RequestId: fmt.Sprintf("task-billing:%d:adjustment", id), Other: `{"task_billing_event":"adjustment","admin_info":{"statement_snapshot":{"billing_mode":"token"}}}`}
		require.NoError(t, db.Create(&log).Error)
		var page consumptionPage
		require.NoError(t, readConsumptionTasks(ctx, consumptionDay{Day: s.day, Source: consumptionTasks}, []consumptionTaskRow{row}, &page))
		require.Len(t, page.Rows, 1)
		f := page.Rows[0]
		assert.Equal(t, tc.unit, f.Unit)
		assert.Equal(t, tc.original, f.Line.OriginalQuota)
		assert.Equal(t, tc.images, f.Line.ChargedImages)
		assert.Equal(t, tc.tokens, f.Line.Customer.TaskTokens)
		assert.Equal(t, common.GetPointer[int64](88), f.Line.Upstream.TaskTokens)
		assert.Equal(t, testQuota(50), f.Line.FinalQuota)
	}
}

func TestConsumptionImageCachePeriods(t *testing.T) {
	ctx, _, _, s := consumptionDayFixture(t, "parallel")
	for _, n := range []int64{0, 9} {
		row := consumptionTaskRow{ID: 1, UserId: 7, AppID: 3, Status: TaskStatusSuccess, FinishTime: s.day + 10, BillingState: TaskBillingStateSettled,
			PrivateData: []byte(fmt.Sprintf(`{"billing_context":{"settlement_calculation":{"billing_unit":"token","steps":42}},
			"image_task":{"usage":{"cache_write_tokens_reported":true,"claude_cache_creation_5_m_tokens":%[1]d,
			"claude_cache_creation_1_h_tokens":%[1]d,"prompt_tokens_details":{"cache_write_tokens":0,
			"cache_write_tokens_details":{"ttl_30m_tokens":%[1]d,"ttl_12h_tokens":%[1]d}}}}}`, n))}
		var page consumptionPage
		require.NoError(t, readConsumptionTasks(ctx, consumptionDay{Day: s.day, Source: consumptionTasks}, []consumptionTaskRow{row}, &page))
		require.Len(t, page.Rows, 1)
		l := page.Rows[0].Line
		assert.Equal(t, common.GetPointer[int64](0), l.Usage.CacheWriteTokens)
		for _, ttl := range []*int64{l.Customer.Write5m, l.Customer.Write30m, l.Usage.CacheWrite1hTokens, l.Usage.CacheWrite12hTokens} {
			if n == 0 {
				assert.Nil(t, ttl)
			} else {
				assert.Equal(t, &n, ttl)
			}
		}
	}
}

func TestConsumptionStorageClosure(t *testing.T) {
	ctx, db, w, s := consumptionDayFixture(t, "parallel")
	closed := ArkPrefixCache{ID: "closed", KeyDigest: "closed", StorageExpr: "saved", UserID: 7, TokenID: 3, Model: "m", FundsClosedAt: s.day + 7500}
	waiting := ArkPrefixCache{ID: "waiting", KeyDigest: "waiting", StorageExpr: "saved", UserID: 7, TokenID: 3, Model: "m"}
	require.NoError(t, db.Create(&closed).Error)
	require.NoError(t, db.Create(&waiting).Error)
	hours := []ArkPrefixCacheHour{
		{CacheID: closed.ID, Evidence: "closed", HourStart: s.day, Tokens: 30, Quota: 12},
		{CacheID: closed.ID, Evidence: "settled", HourStart: s.day + 3600, Tokens: 20, Quota: 0, SettledAt: s.day + 7200},
		{CacheID: waiting.ID, Evidence: "last", HourStart: s.day, Tokens: 40, Quota: 13},
		{CacheID: waiting.ID, Evidence: "released", HourStart: s.day + 3600, Tokens: 70, Quota: 18},
	}
	require.NoError(t, db.Create(&hours).Error)
	require.NoError(t, w.build(ctx, s.day, s.day+100000, readConsumptionPage))
	var opens []consumptionOpen
	require.NoError(t, db.Find(&opens).Error)
	require.Len(t, opens, 2)
	ids := []int64{hours[2].ID, hours[3].ID}
	require.ElementsMatch(t, ids, []int64{opens[0].SourceID, opens[1].SourceID})
	var before consumptionDaily
	require.NoError(t, db.Take(&before).Error)
	assert.Zero(t, before.MissingAmount)
	assert.Equal(t, testQuota(0), before.StorageQuota)
	assert.Equal(t, common.GetPointer[int64](20), before.Customer.TokenHours)
	require.NoError(t, db.Model(&hours[2]).Update("settled_at", s.day+100001).Error)
	require.NoError(t, db.Model(&waiting).Update("funds_closed_at", s.day+100001).Error)
	for range 2 {
		require.NoError(t, w.refreshOpen(ctx, consumptionDay{Day: s.day, Source: consumptionHours}, ids))
	}
	require.NoError(t, db.Find(&opens).Error)
	assert.Empty(t, opens)
	var details []consumptionDetail
	require.NoError(t, db.Find(&details).Error)
	require.Len(t, details, 2)
	assert.ElementsMatch(t, []int64{hours[1].ID, hours[2].ID}, []int64{details[0].SourceID, details[1].SourceID})
	var daily []consumptionDaily
	require.NoError(t, db.Find(&daily).Error)
	require.Len(t, daily, 1)
	assert.Zero(t, daily[0].Customer.Calls)
	assert.Equal(t, common.GetPointer[int64](60), daily[0].Customer.TokenHours)
	assert.Zero(t, daily[0].MissingAmount)
	assert.Equal(t, testQuota(13), daily[0].StorageQuota)
	assert.Equal(t, daily[0].StorageQuota, daily[0].FinalQuota)
	assert.Equal(t, testQuota(13), daily[0].OriginalQuota)
}
