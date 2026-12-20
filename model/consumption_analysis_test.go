package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConsumptionAnalysis(t *testing.T) {
	ctx, db, r, w, s := consumptionReaderFixture(t, "parallel")
	first := s.day
	_, old := consumptionTestLog(t, first, 1, 1)
	old.Line.Usage.PromptTokens = common.GetPointer[int64](80)
	_, other := consumptionTestLog(t, first, 2, 1)
	other.Model = "second"
	other.Line.Usage.PromptTokens = common.GetPointer[int64](1)
	publishConsumptionDay(t, ctx, w, s, old, other)
	s.day += 86400
	_, a := consumptionTestLog(t, s.day, 3, 30)
	_, b := consumptionTestLog(t, s.day, 4, 20)
	_, c := consumptionTestLog(t, s.day, 5, 10)
	_, d := consumptionTestLog(t, s.day, 6, 40)
	a.Address = "https://one.example/v1"
	b.Address = "https://one.example/v2"
	c.Address = "https://two.example/v2"
	a.Provider, b.Provider = "up-model", "up-model"
	b.Line.Group.ChannelID = 3
	a.Line.ContractRatio = common.GetPointer(0.8)
	b.Line.ContractRatio = common.GetPointer(0.85)
	a.Line.OriginalQuota = testQuota(0)
	c.Line.OriginalQuota = testQuota(15)
	b.Key = []any{"batch", "job-A", "line-1"}
	c.Key = []any{"batch", "job-A", "line-2"}
	a.Line.Usage.PromptTokens = common.GetPointer[int64](90)
	b.Line.Usage.PromptTokens = common.GetPointer[int64](0)
	c.Line.Usage.PromptTokens = common.GetPointer[int64](0)
	d.Model = "second"
	d.Line.Usage.PromptTokens = common.GetPointer[int64](60)
	publishConsumptionDay(t, ctx, w, s, a, b, c, d)
	f := ConsumptionFilter{View: "self", Start: s.day, End: s.day + 86400, Group: "model", Order: "amount"}
	now := f.End + dailyReportCloseDelay
	read := func(actor, limit int) ConsumptionPage {
		t.Helper()
		set, err := r.Select(ctx, actor, f, now)
		require.NoError(t, err)
		page, _, err := r.Read(ctx, actor, set, ConsumptionCursor{}, limit, &ConsumptionNames{})
		require.NoError(t, err)
		return page
	}
	p := read(7, 1)
	require.Len(t, p.Rows, 1)
	assert.True(t, p.More)
	assert.Equal(t, "model", p.Rows[0].Model)
	assert.Equal(t, testQuota(60), p.Rows[0].Charge.FinalQuota)
	assert.Equal(t, testQuota(35), p.Rows[0].Charge.OriginalQuota)
	assert.Zero(t, p.Rows[0].Charge.MissingOriginal)
	discounts := &ConsumptionDiscounts{Count: 2, Min: a.Line.ContractRatio, Max: b.Line.ContractRatio, Missing: 1}
	assert.Equal(t, discounts, p.Rows[0].Charge.Discounts)
	f.Model = "model"
	for _, group := range []string{"key", "day"} {
		f.Group = group
		p = read(7, 5)
		require.Len(t, p.Rows, 1)
		assert.Equal(t, discounts, p.Rows[0].Charge.Discounts)
	}
	f.Group, f.Order = "dispatch", ""
	assert.Equal(t, &ConsumptionDispatches{Regular: 1, Batch: 2, Batches: 1}, read(7, 1).Dispatches)
	f.Dispatch, f.Group = "batch", "total"
	p = read(7, 1)
	require.Len(t, p.Rows, 1)
	assert.Equal(t, testQuota(30), p.Rows[0].Charge.FinalQuota)
	assert.Equal(t, testQuota(35), p.Rows[0].Charge.OriginalQuota)
	assert.Zero(t, p.Rows[0].Charge.MissingOriginal)
	assert.Equal(t, "0", string(p.Rows[0].Usage.Values["prompt_tokens"]))
	f.Group = "detail"
	p = read(7, 5)
	require.Len(t, p.Rows, 2)
	assert.Equal(t, "batch", p.Rows[0].Dispatch)
	assert.ElementsMatch(t, []*int64{testQuota(20), testQuota(15)}, []*int64{p.Rows[0].Charge.OriginalQuota, p.Rows[1].Charge.OriginalQuota})
	raw, err := common.Marshal(p)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "job-A")
	f = ConsumptionFilter{View: "self", Start: s.day, End: s.day + 86400, Group: "model", Metric: "prompt_tokens"}
	p = read(7, 1)
	require.Len(t, p.Rows, 1)
	assert.Equal(t, "model", p.Rows[0].Model)
	assert.EqualValues(t, 3, p.Rows[0].Usage.Calls)
	assert.Equal(t, "90", string(p.Rows[0].Usage.Values["prompt_tokens"]))

	f = ConsumptionFilter{View: "admin", Start: first, End: s.day + 86400, CompareFrom: s.day, Group: "model", Metric: "prompt_tokens", Order: "delta"}
	p = read(9, 1)
	require.Len(t, p.Rows, 1)
	assert.True(t, p.More)
	assert.Equal(t, "second", p.Rows[0].Model)
	assert.EqualValues(t, 1, p.Rows[0].Usage.Calls)
	assert.Equal(t, common.GetPointer(float64(1)), p.Rows[0].Previous)
	assert.Equal(t, "60", string(p.Rows[0].Usage.Values["prompt_tokens"]))
	f.Order = ""
	assert.Equal(t, "model", read(9, 1).Rows[0].Model)
	f.Metric = "final_quota"
	_, err = r.Select(ctx, 9, f, now)
	require.ErrorIs(t, err, ErrConsumptionScope)
	f = ConsumptionFilter{View: "upstream", Start: s.day, End: s.day + 86400, Group: "host_model", Host: "one.example"}
	p = read(9, 10)
	require.Len(t, p.Rows, 1)
	assert.Equal(t, "up-model", p.Rows[0].Upstream.Provider)
	assert.EqualValues(t, 2, p.Rows[0].Upstream.Usage.Calls)
	f.Group = "detail"
	assert.Len(t, read(9, 10).Rows, 2)
	f.Dispatch = "batch"
	p = read(9, 10)
	require.Len(t, p.Rows, 1)
	assert.Nil(t, p.Rows[0].Charge)
	assert.Nil(t, p.Rows[0].Usage)
	assert.EqualValues(t, 3, p.Rows[0].Upstream.ChannelID)
	f.View = "self"
	_, err = r.Select(ctx, 7, f, now)
	require.ErrorIs(t, err, ErrConsumptionScope)
	previous := DB
	DB = db
	t.Cleanup(func() { DB = previous })
	require.ErrorIs(t, SaveConsumptionHostName(ctx, 9, "https://one.example/v1", "invalid"), ErrConsumptionScope)
	require.NoError(t, SaveConsumptionHostName(ctx, 9, "one.example", "Example"))
	require.NoError(t, SaveConsumptionHostName(ctx, 9, "one.example", "Example 2"))
	names, err := ConsumptionHostNames(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"one.example": "Example 2"}, names)
	f.View = "upstream"
	assert.Len(t, read(9, 10).Rows, 1)
	require.NoError(t, SaveConsumptionHostName(ctx, 9, "one.example", ""))
	names, err = ConsumptionHostNames(ctx)
	require.NoError(t, err)
	assert.Empty(t, names)
}

func TestConsumptionSpecializedRankingCalls(t *testing.T) {
	ctx, _, reader, worker, day := consumptionReaderFixture(t, "parallel")
	previous := day.day
	_, old := consumptionTestLog(t, previous, 1, 1)
	old.Line.Usage.PromptTokens = common.GetPointer[int64](20)
	_, oldOnly := consumptionTestLog(t, previous, 2, 1)
	oldOnly.Model = "missing"
	publishConsumptionDay(t, ctx, worker, day, old, oldOnly)

	day.day += 86400
	_, known := consumptionTestLog(t, day.day, 3, 1)
	known.Line.Usage.PromptTokens = common.GetPointer[int64](10)
	_, sameKey := consumptionTestLog(t, day.day, 4, 1)
	sameKey.Line.Usage.PromptTokens = nil
	_, otherKey := consumptionTestLog(t, day.day, 5, 1)
	otherKey.Line.Group.TokenID++
	otherKey.Line.Usage.PromptTokens = nil
	_, zero := consumptionTestLog(t, day.day, 6, 1)
	zero.Model = "zero"
	zero.Line.Usage.PromptTokens = common.GetPointer[int64](0)
	_, missing := consumptionTestLog(t, day.day, 7, 1)
	missing.Model = oldOnly.Model
	missing.Line.Usage.PromptTokens = nil
	otherLog, _ := consumptionTestLog(t, day.day, 8, 1)
	otherLog.UserId = 8
	otherUser, err := (consumptionLogRow{Log: otherLog}).fact(3, nil)
	require.NoError(t, err)
	require.NotNil(t, otherUser)
	publishConsumptionDay(t, ctx, worker, day, known, sameKey, otherKey, zero, missing, *otherUser)

	filter := ConsumptionFilter{
		View: "self", Start: day.day, End: day.day + 86400, Group: "model", Metric: "prompt_tokens",
	}
	read := func(actor int, f ConsumptionFilter) []ConsumptionRow {
		t.Helper()
		set, err := reader.Select(ctx, actor, f, filter.End+dailyReportCloseDelay)
		require.NoError(t, err)
		page, _, err := reader.Read(ctx, actor, set, ConsumptionCursor{}, 5, &ConsumptionNames{})
		require.NoError(t, err)
		return page.Rows
	}

	rows := read(7, filter)
	require.Len(t, rows, 2)
	assert.Equal(t, known.Model, rows[0].Model)
	assert.EqualValues(t, 3, rows[0].Usage.Calls)
	assert.Equal(t, "10", string(rows[0].Usage.Values["prompt_tokens"]))
	assert.Equal(t, zero.Model, rows[1].Model)
	assert.Equal(t, "0", string(rows[1].Usage.Values["prompt_tokens"]))

	regular := filter
	regular.Model, regular.Dispatch = known.Model, "regular"
	rows = read(7, regular)
	require.Len(t, rows, 1)
	assert.EqualValues(t, 3, rows[0].Usage.Calls)
	assert.Equal(t, "10", string(rows[0].Usage.Values["prompt_tokens"]))
	regular.TokenID = known.Line.Group.TokenID
	rows = read(7, regular)
	require.Len(t, rows, 1)
	assert.EqualValues(t, 2, rows[0].Usage.Calls)

	comparison := filter
	comparison.View, comparison.UserID = "admin", 7
	comparison.Start, comparison.CompareFrom = previous, day.day
	rows = read(9, comparison)
	require.Len(t, rows, 2)
	assert.Equal(t, known.Model, rows[0].Model)
	assert.EqualValues(t, 3, rows[0].Usage.Calls)
	assert.Equal(t, "10", string(rows[0].Usage.Values["prompt_tokens"]))
	assert.Equal(t, common.GetPointer(float64(20)), rows[0].Previous)
	assert.Equal(t, zero.Model, rows[1].Model)
	assert.Nil(t, rows[1].Previous)
}

func TestConsumptionChannelHosts(t *testing.T) {
	ctx, db, r, w, s := consumptionReaderFixture(t, "parallel")
	channels := []Channel{
		{Id: 2, Name: "Named channel", BaseURL: common.GetPointer("https://One.example:443/v1")},
		{Id: 3, BaseURL: common.GetPointer("http://one.example.:8080/router")},
		{Id: 5, Type: constant.ChannelTypeAli},
		{Id: 6, BaseURL: common.GetPointer("https://192.0.2.7:8443/v1")},
		{Id: 7, BaseURL: common.GetPointer("https://[2001:db8:0:0::7]:8443/v1")},
		{Id: 8, BaseURL: common.GetPointer("https://one.example/?private=1")},
	}
	require.NoError(t, db.Create(&channels).Error)
	var facts []consumptionFact
	for i, entry := range []struct {
		id      int
		address string
	}{
		{2, "https://old.example/v1"}, {3, "channel:3"},
		{4, "https://old.example/v1"}, {4, "https://one.example/v1"},
		{5, "channel:5"}, {6, "channel:6"}, {7, "channel:7"}, {8, "https://one.example/v1"},
	} {
		_, fact := consumptionTestLog(t, s.day, i+1, 1)
		fact.Line.Group.ChannelID = entry.id
		fact.Address = entry.address
		facts = append(facts, fact)
	}
	_, customerOnly := consumptionTestLog(t, s.day, 9, 1)
	customerOnly.Line.Upstream = consumptionMeters{}
	publishConsumptionDay(t, ctx, w, s, append(facts, customerOnly)...)
	f := ConsumptionFilter{View: "upstream", Start: s.day, End: s.day + 86400, Group: "detail"}
	selectHost := func(host string) ConsumptionSelection {
		t.Helper()
		f.Host = host
		set, err := r.Select(ctx, 9, f, f.End+dailyReportCloseDelay)
		require.NoError(t, err)
		return set
	}
	read := func(set ConsumptionSelection) []ConsumptionRow {
		t.Helper()
		page, _, err := r.Read(ctx, 9, set, ConsumptionCursor{}, 25, &ConsumptionNames{})
		require.NoError(t, err)
		return page.Rows
	}
	rows := read(selectHost(""))
	require.Len(t, rows, 8)
	for _, row := range rows {
		u := row.Upstream
		switch u.ChannelID {
		case 2:
			assert.Equal(t, "Named channel", u.ChannelName)
			assert.Equal(t, "https://old.example/v1", u.Address)
			assert.Equal(t, "one.example", u.Host)
		case 4:
			assert.Empty(t, u.ChannelName)
		case 8:
			assert.Empty(t, u.Host)
		}
	}
	for host, ids := range map[string][]int{"one.example": {2, 3, 4}, "old.example": {4}, "dashscope.aliyuncs.com": {5}, "192.0.2.7": {6}, "2001:db8::7": {7}, "none.example": {}} {
		var actual []int
		for _, row := range read(selectHost(host)) {
			assert.Equal(t, host, row.Upstream.Host)
			actual = append(actual, row.Upstream.ChannelID)
		}
		assert.ElementsMatch(t, ids, actual, host)
	}
	channelSummary := selectHost("one.example")
	channelSummary.Filter.Group = "channel"
	channelsInReport := read(channelSummary)
	require.Len(t, channelsInReport, 3)
	assert.Equal(t, 2, channelsInReport[0].Upstream.ChannelID)
	assert.Equal(t, "Named channel", channelsInReport[0].Upstream.ChannelName)
	dispatch := selectHost("one.example")
	dispatch.Filter.Group = "dispatch"
	page, _, err := r.Read(ctx, 9, dispatch, ConsumptionCursor{}, 1, &ConsumptionNames{})
	require.NoError(t, err)
	assert.Equal(t, &ConsumptionDispatches{Regular: 3}, page.Dispatches)
	raw, err := common.Marshal(selectHost("one.example"))
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "Named channel")
	require.NoError(t, db.Model(&Channel{}).Where("id=2").Update("base_url", "https://new.example").Error)
	var frozen ConsumptionSelection
	require.NoError(t, common.Unmarshal(raw, &frozen))
	assert.Len(t, read(frozen), 3)
	assert.Len(t, read(selectHost("one.example")), 2)
	assert.Len(t, read(selectHost("new.example")), 1)
}

func TestConsumptionDailyAmountPages(t *testing.T) {
	ctx, db, r, w, s := consumptionReaderFixture(t, "parallel")
	first := s.day
	for i, amount := range []int{10, 80, 0, 80, 0} {
		s.day = first + int64(i)*86400
		if i == 2 {
			require.NoError(t, db.Create(&BillingStatementRetention{PeriodStart: naturalMonthStartAt(s.day), Status: BillingStatementRetentionComplete}).Error)
			publishConsumptionDay(t, ctx, w, s)
			continue
		}
		_, f := consumptionTestLog(t, s.day, i+1, amount)
		if i == 4 {
			f.Line.FinalQuota, f.Line.OriginalQuota = nil, nil
		}
		publishConsumptionDay(t, ctx, w, s, f)
	}
	filter := ConsumptionFilter{Start: first, End: s.day + 86400, Group: "day", View: "self", Order: "amount"}
	for _, want := range [][]int64{{1, 3, 0, 2, 4}, {0, 1, 2, 3, 4}} {
		set, err := r.Select(ctx, 7, filter, s.day+100000)
		require.NoError(t, err)
		var days []int64
		var cursor ConsumptionCursor
		for i := 0; i < 3; i++ {
			page, next, err := r.Read(ctx, 7, set, cursor, 2, &ConsumptionNames{})
			require.NoError(t, err)
			assert.Equal(t, i < 2, page.More)
			for _, row := range page.Rows {
				days = append(days, (row.Day-first)/86400)
				if row.Day == first+2*86400 {
					assert.Empty(t, row.Charge.Amounts)
				}
				if row.Day == s.day {
					assert.Empty(t, row.Charge.Amounts)
				}
			}
			cursor = next
		}
		assert.Equal(t, want, days, filter.Order)
		filter.Order = ""
	}
}
