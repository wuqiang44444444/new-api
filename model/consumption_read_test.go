package model

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func consumptionReaderFixture(t *testing.T, mode string) (context.Context, *gorm.DB, ConsumptionReader, consumptionWorker, consumptionTestDay) {
	t.Helper()
	ctx, db, w, s := consumptionDayFixture(t, mode)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	require.NoError(t, db.Migrator().CreateTable(&User{}, &Channel{}))
	for _, id := range []int{7, 8, 9} {
		role := common.RoleCommonUser
		if id == 9 {
			role = common.RoleAdminUser
		}
		require.NoError(t, db.Create(&User{Id: id, AffCode: string(rune(65 + id)), Username: map[int]string{7: "renamed", 8: "other", 9: "admin"}[id], Role: role, Status: common.UserStatusEnabled}).Error)
	}
	return ctx, db, NewConsumptionReader(db, s.day), w, s
}

func TestConsumptionBeforeDiscount(t *testing.T) {
	ctx, _, reader, worker, s := consumptionReaderFixture(t, "parallel")
	start := s.day
	_, discounted := consumptionTestLog(t, start, 1, 80)
	discounted.Line.OriginalQuota = testQuota(100)
	_, regular := consumptionTestLog(t, start, 2, 50)
	regular.Line.ContractRatio = common.GetPointer(0.8)
	_, unknown := consumptionTestLog(t, start, 3, 0)
	unknown.Line.FinalQuota, unknown.Line.OriginalQuota = nil, nil
	publishConsumptionDay(t, ctx, worker, s, discounted, regular, unknown)
	s.day += 86400
	_, originalOnly := consumptionTestLog(t, s.day, 4, 0)
	originalOnly.Line.FinalQuota = nil
	originalOnly.Line.OriginalQuota = testQuota(30)
	publishConsumptionDay(t, ctx, worker, s, originalOnly)

	for _, dispatch := range []string{"", "regular"} {
		f := ConsumptionFilter{View: "admin", Start: start, End: s.day + 86400, Group: "total", Model: "model", Dispatch: dispatch}
		set, err := reader.Select(ctx, 9, f, f.End+dailyReportCloseDelay)
		require.NoError(t, err)
		page, _, err := reader.Read(ctx, 9, set, ConsumptionCursor{}, 25, &ConsumptionNames{})
		require.NoError(t, err)
		require.Len(t, page.Rows, 1)
		row := page.Rows[0]
		assert.EqualValues(t, 4, row.Usage.Calls)
		assert.Equal(t, common.GetPointer[int64](1), page.Active)
		assert.Equal(t, testQuota(180), row.Charge.OriginalQuota)
		assert.Equal(t, testQuota(130), row.Charge.FinalQuota)
		assert.EqualValues(t, 1, row.Charge.MissingOriginal)
		assert.EqualValues(t, 2, row.Charge.MissingAmount)
	}
}

func TestConsumptionReadDatabase(t *testing.T) {
	ctx, db, r, w, s := consumptionReaderFixture(t, "parallel")
	f := ConsumptionFilter{View: "self", Start: s.day, End: s.day + 3*86400, Group: "total"}
	now := f.End + dailyReportCloseDelay
	page := func(actor int, f ConsumptionFilter) ConsumptionPage {
		t.Helper()
		set, err := r.Select(ctx, actor, f, now)
		require.NoError(t, err)
		out, _, err := r.Read(ctx, actor, set, ConsumptionCursor{}, 25, &ConsumptionNames{})
		require.NoError(t, err)
		return out
	}
	empty := page(7, f)
	require.Len(t, empty.Calendar, 3)
	assert.Equal(t, "not_started", empty.Calendar[0].Status)
	assert.Empty(t, empty.Rows)
	a, first := consumptionTestLog(t, s.day, 1, 80)
	a.TokenName = "old key"
	a.Username = "historical"
	a.Quota = 82
	a.CompletionTokens = 4
	_, second := consumptionTestLog(t, s.day, 2, 0)
	first.CustomerName, first.TokenName = a.Username, a.TokenName
	first.Provider = "secret-provider"
	first.Expression = "p * 2"
	first.Line.ChargedImages = common.GetPointer(int64(2))
	first.Line.Customer.Read = recordedTokens(0)
	first.Line.ContractID, first.Line.ContractVersion = 17, 3
	second.Line.Customer.Input = recordedTokens(600)
	publishConsumptionDay(t, ctx, w, s, first, second, videoEvidence(s.day, 5, 8, common.GetPointer(int64(3))))
	out := page(7, f)
	require.Len(t, out.Rows, 1)
	assert.EqualValues(t, 2, out.Rows[0].Usage.Calls)
	assert.Equal(t, "0", string(out.Rows[0].Usage.Values["read"]))
	assert.Equal(t, "600", string(out.Rows[0].Usage.Values["input"]))
	assert.Equal(t, common.GetPointer(int64(2)), out.Rows[0].Charge.ChargedImages)
	assert.Equal(t, testQuota(80), out.Rows[0].Charge.FinalQuota)
	assert.Empty(t, out.Rows[0].Charge.Expression)
	f.Group = "detail"
	out = page(7, f)
	require.Len(t, out.Rows, 2)
	data, err := common.Marshal(out)
	require.NoError(t, err)
	assert.Contains(t, string(data), "p * 2")
	assert.Contains(t, string(data), "historical")
	assert.NotContains(t, string(data), "secret-provider")
	assert.NotContains(t, string(data), "pricing_snapshot")
	f.AppID = 4
	assert.Empty(t, page(7, f).Rows)
	f.View = "upstream"
	_, err = r.Select(ctx, 7, f, now)
	require.ErrorIs(t, err, ErrConsumptionScope)
	require.NoError(t, db.Model(&consumptionDetail{}).Where("user_id=7").Update("model_id", 987654).Error)
	f.View, f.AppID = "self", 0
	set, err := r.Select(ctx, 7, f, now)
	require.NoError(t, err)
	_, _, err = r.Read(ctx, 7, set, ConsumptionCursor{}, 25, &ConsumptionNames{})
	require.Error(t, err)
}

func TestConsumptionReadContinuation(t *testing.T) {
	ctx, db, r, w, s := consumptionReaderFixture(t, "sqlite")
	day := s.day
	publishConsumptionDay(t, ctx, w, s, videoEvidence(day, 1, 7, nil), videoEvidence(day, 2, 8, nil), videoEvidence(day, 3, 7, nil))
	selectFor := func(user int) ConsumptionSelection {
		f := ConsumptionFilter{View: "self", Start: day, End: day + 2*86400, Group: "detail"}
		if user == 9 {
			f.View = "admin"
		}
		set, err := r.Select(ctx, user, f, f.End+dailyReportCloseDelay)
		require.NoError(t, err)
		return set
	}
	first, other := selectFor(7), selectFor(8)
	page, cur, err := r.Read(ctx, 7, first, ConsumptionCursor{}, 1, &ConsumptionNames{})
	require.NoError(t, err)
	require.True(t, page.More)
	data, err := common.Marshal(first)
	require.NoError(t, err)
	var resumed ConsumptionSelection
	require.NoError(t, common.Unmarshal(data, &resumed))
	s.day += 86400
	publishConsumptionDay(t, ctx, w, s, videoEvidence(s.day, 4, 7, nil))
	tail, _, err := r.Read(ctx, 7, resumed, cur, 2, &ConsumptionNames{})
	require.NoError(t, err)
	require.Len(t, tail.Rows, 1)
	assert.NotEqual(t, page.Rows[0].Reference, tail.Rows[0].Reference)
	assert.Equal(t, day, tail.Rows[0].Day)
	assert.Len(t, selectFor(7).Pins, 2)
	initial := consumptionWorker{UsageReportTaskType, "owner"}
	require.NoError(t, initial.complete(ctx, day, consumptionTasks, []consumptionFact{videoEvidence(day, 1, 7, common.GetPointer(int64(10000000)))}))
	require.ErrorIs(t, r.Validate(ctx, 7, resumed, true), ErrConsumptionChanged)
	require.NoError(t, r.Validate(ctx, 8, other, true))
	require.ErrorIs(t, r.Validate(ctx, 7, other, true), ErrConsumptionScope)
	require.NoError(t, db.Create(&consumptionException{Day: day, UserID: 7, Level: "range", Reason: "ownership"}).Error)
	bad := selectFor(7)
	require.ErrorIs(t, r.Validate(ctx, 7, bad, true), ErrConsumptionScope)
	safe, _, err := r.Read(ctx, 7, bad, ConsumptionCursor{}, 10, &ConsumptionNames{})
	require.NoError(t, err)
	require.Len(t, safe.Rows, 1)
	assert.Equal(t, s.day, safe.Rows[0].Day)
	platform, _, err := r.Read(ctx, 9, selectFor(9), ConsumptionCursor{}, 10, &ConsumptionNames{})
	require.NoError(t, err)
	require.True(t, platform.Calendar[0].Gap)
	require.Len(t, platform.Rows, 2)
	assert.Equal(t, 8, platform.Rows[0].UserID)
	require.NoError(t, db.Model(&User{}).Where("id=8").Update("status", common.UserStatusDisabled).Error)
	require.ErrorIs(t, r.Validate(ctx, 8, other, true), ErrConsumptionScope)
}

func TestConsumptionReadKnownZeroAndRangeGap(t *testing.T) {
	ctx, db, r, w, s := consumptionReaderFixture(t, "parallel")
	publishConsumptionDay(t, ctx, w, s)
	f := ConsumptionFilter{View: "self", Start: s.day, End: s.day + 86400, Group: "total"}
	now := f.End + dailyReportCloseDelay
	set, err := r.Select(ctx, 7, f, now)
	require.NoError(t, err)
	page, _, err := r.Read(ctx, 7, set, ConsumptionCursor{}, 1, &ConsumptionNames{})
	require.NoError(t, err)
	assert.Empty(t, page.Rows)
	require.Len(t, page.Calendar, 1)
	assert.False(t, page.Calendar[0].SourceComplete)

	month := naturalMonthStartAt(s.day)
	require.NoError(t, db.Create(&BillingStatementRetention{PeriodStart: month, Status: BillingStatementRetentionComplete}).Error)
	require.ErrorIs(t, r.Validate(ctx, 7, set, true), ErrConsumptionChanged)
	set, err = r.Select(ctx, 7, f, now)
	require.NoError(t, err)
	page, _, err = r.Read(ctx, 7, set, ConsumptionCursor{}, 1, &ConsumptionNames{})
	require.NoError(t, err)
	require.Len(t, page.Rows, 1)
	assert.Equal(t, "published", page.Calendar[0].Status)
	assert.True(t, page.Calendar[0].SourceComplete)
	assert.Equal(t, common.GetPointer(int64(0)), page.Rows[0].Charge.FinalQuota)
	partial := f
	partial.Start -= 86400
	selected, err := r.Select(ctx, 7, partial, now)
	require.NoError(t, err)
	page, _, err = r.Read(ctx, 7, selected, ConsumptionCursor{}, 1, &ConsumptionNames{})
	require.NoError(t, err)
	require.Len(t, page.Calendar, 2)
	assert.NotEqual(t, "published", page.Calendar[0].Status)
	assert.Equal(t, 1, page.Published)
	require.Len(t, page.Rows, 1)
	assert.Equal(t, common.GetPointer(int64(0)), page.Rows[0].Charge.FinalQuota)
	f.Group = "day"
	dates, err := r.Select(ctx, 7, f, now)
	require.NoError(t, err)
	empty, _, err := r.Read(ctx, 7, dates, ConsumptionCursor{}, 1, &ConsumptionNames{})
	require.NoError(t, err)
	require.Len(t, empty.Rows, 1)
	assert.Equal(t, s.day, empty.Rows[0].Day)
	assert.Empty(t, empty.Rows[0].Charge.Amounts)
	f.View = "admin"
	gap := consumptionException{Day: s.day, UserID: 8, Level: "range", Reason: "evidence"}
	require.NoError(t, db.Create(&gap).Error)
	admin, err := r.Select(ctx, 9, f, now)
	require.NoError(t, err)
	page, _, err = r.Read(ctx, 9, admin, ConsumptionCursor{}, 5, &ConsumptionNames{})
	require.NoError(t, err)
	assert.EqualValues(t, 1, page.Calendar[0].Ranges)
	assert.False(t, page.Calendar[0].SourceComplete)
	gap.UserID = 6
	require.NoError(t, db.Create(&gap).Error)
	require.NoError(t, db.Create(&consumptionRevision{Day: s.day, UserID: 6, Revision: 1}).Error)
	require.ErrorIs(t, r.Validate(ctx, 9, admin, true), ErrConsumptionChanged)
	require.NoError(t, r.Validate(ctx, 7, set, true))
	require.NoError(t, db.Create(&BillingStatementRetention{UserId: 7, PeriodStart: month, Status: BillingStatementRetentionPartial}).Error)
	require.ErrorIs(t, r.Validate(ctx, 7, set, true), ErrConsumptionChanged)
	f.View, f.Group = "self", "total"
	unconfirmed, err := r.Select(ctx, 7, f, now)
	require.NoError(t, err)
	page, _, err = r.Read(ctx, 7, unconfirmed, ConsumptionCursor{}, 1, &ConsumptionNames{})
	require.NoError(t, err)
	assert.False(t, page.Calendar[0].SourceComplete)
	assert.Equal(t, "partial", page.Calendar[0].SourceGap)
	assert.Empty(t, page.Rows)
}

func TestConsumptionReadFilePermissions(t *testing.T) {
	ctx, db, r, w, s := consumptionReaderFixture(t, "sqlite")
	old := DB
	DB = db
	t.Cleanup(func() { DB = old })
	publishConsumptionDay(t, ctx, w, s)
	f := ConsumptionFilter{View: "admin", Start: s.day, End: s.day + 86400, Group: "total", UserID: 9}
	file := CustomerExportArtifactFile{ObjectKey: "fixture", SizeBytes: 100, Sha256: consumptionDigest("fixture")}
	artifact, err := common.Marshal(CustomerExportArtifact{Files: []CustomerExportArtifactFile{file}, ExpiresAt: f.End + 100})
	require.NoError(t, err)
	selection, err := r.Select(ctx, 9, f, f.End+dailyReportCloseDelay)
	require.NoError(t, err)
	filters, err := common.Marshal(CustomerExportFilters{Consumption: &selection, StartTimestamp: f.Start, EndTimestamp: f.End})
	require.NoError(t, err)
	job := CustomerExportJob{UserId: 9, TargetUserId: 9, JobType: CustomerExportJobTypeConsumption, Filters: string(filters), Artifact: string(artifact), Status: CustomerExportJobStatusSucceeded, ExpiresAt: f.End + 100}
	require.NoError(t, r.CheckArtifact(ctx, 9, job, file, f, f.End))
	require.ErrorIs(t, r.CheckArtifact(ctx, 9, job, file, f, f.End+100), ErrConsumptionScope)
	changed := file
	changed.Sha256 = consumptionDigest("wrong")
	require.ErrorIs(t, r.CheckArtifact(ctx, 9, job, changed, f, f.End), ErrConsumptionScope)
	f.UserID = 7
	require.ErrorIs(t, r.CheckArtifact(ctx, 9, job, file, f, f.End), ErrConsumptionScope)
	f.UserID = 9
	require.NoError(t, db.Model(&User{}).Where("id=9").Update("role", common.RoleCommonUser).Error)
	require.ErrorIs(t, r.CheckArtifact(ctx, 9, job, file, f, f.End), ErrConsumptionScope)
}

func TestConsumptionReadReceiptScope(t *testing.T) {
	ctx, db, r, w, s := consumptionReaderFixture(t, "parallel")
	require.NoError(t, db.Migrator().CreateTable(&UpstreamUsageBinding{}, &UpstreamUsageReceipt{}))
	l, _ := consumptionTestLog(t, s.day, 1, 80)
	l.TokenId = 3
	l.IsStream = true
	l.Other = `{"stream_status":{"end_reason":"client_gone"},"billing_mode":"token","usage_semantic":"openai"}`
	require.NoError(t, db.Create(&l).Error)
	base := "https://example.test/v1"
	c := Channel{Id: 2, BaseURL: &base, Key: "fixture"}
	require.NoError(t, db.Create(&c).Error)
	call := UpstreamUsageCall{ID: "fixture", Version: 2, Scope: UpstreamUsageCredentialScope(UpstreamUsageBaseURL(base), c.Key)}
	b := UpstreamUsageBinding{LogID: 1, RequestID: l.RequestId, ChannelID: 2, Identity: upstreamUsageIdentity(call), Scope: call.Scope, CallID: call.ID}
	require.NoError(t, db.Create(&b).Error)
	var result consumptionPage
	require.NoError(t, readConsumptionLogs(ctx, consumptionDay{Day: s.day}, []consumptionLogRow{{Log: l}}, &result))
	require.Len(t, result.Rows, 1)
	publishConsumptionDay(t, ctx, w, s, result.Rows[0])
	var alias ProviderURLGroupDisplayName
	require.NoError(t, db.Take(&alias).Error)
	f := ConsumptionFilter{View: "upstream", Start: s.day, End: s.day + 86400, ChannelID: 2, AddressID: alias.Id, Group: "detail"}
	sel, err := r.Select(ctx, 9, f, f.End+dailyReportCloseDelay)
	require.NoError(t, err)
	page, _, err := r.Read(ctx, 9, sel, ConsumptionCursor{}, 5, &ConsumptionNames{})
	require.NoError(t, err)
	require.Len(t, page.Rows, 1)
	require.NotNil(t, page.Rows[0].Upstream)
	assert.Equal(t, "pending", page.Rows[0].Upstream.ReceiptStatus)
	_, _, err = r.ReceiptCandidates(ctx, 9, sel, 0, true)
	require.ErrorIs(t, err, ErrConsumptionScope)
	candidates, next, err := r.ReceiptCandidates(ctx, 9, sel, 0, false)
	require.NoError(t, err)
	require.Len(t, candidates, 1)
	assert.EqualValues(t, 1, candidates[0].LogID)
	require.Positive(t, next)
	require.NoError(t, db.Model(&Channel{}).Where("id=2").Update("key", "changed").Error)
	_, _, err = r.ReceiptCandidates(ctx, 9, sel, 0, false)
	require.ErrorIs(t, err, ErrConsumptionScope)
	require.NoError(t, db.Model(&Channel{}).Where("id=2").Updates(map[string]any{"base_url": "https://other.example.test", "key": "fixture"}).Error)
	_, _, err = r.ReceiptCandidates(ctx, 9, sel, 0, false)
	require.ErrorIs(t, err, ErrConsumptionScope)
	require.NoError(t, db.Model(&Channel{}).Where("id=2").Updates(map[string]any{"base_url": base, "key": "fixture"}).Error)
	require.NoError(t, db.Create(&UpstreamUsageReceipt{LogID: 1, RequestID: l.RequestId, ChannelID: 2, Identity: "older-scope"}).Error)
	candidates, _, err = r.ReceiptCandidates(ctx, 9, sel, 0, false)
	require.NoError(t, err)
	assert.Empty(t, candidates)
	page, _, err = r.Read(ctx, 9, sel, ConsumptionCursor{}, 5, &ConsumptionNames{})
	require.NoError(t, err)
	require.Len(t, page.Rows, 1)
	assert.Equal(t, "pending", page.Rows[0].Upstream.ReceiptStatus)
	items, err := w.pending(ctx, s.day, consumptionLogs, 0)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.NoError(t, w.receipts(ctx, s.day, items))
	require.ErrorIs(t, r.Validate(ctx, 9, sel, true), ErrConsumptionChanged)
	sel, err = r.Select(ctx, 9, f, f.End+dailyReportCloseDelay)
	require.NoError(t, err)
	page, _, err = r.Read(ctx, 9, sel, ConsumptionCursor{}, 5, &ConsumptionNames{})
	require.NoError(t, err)
	require.Len(t, page.Rows, 1)
	assert.Equal(t, "included", page.Rows[0].Upstream.ReceiptStatus)
}
func TestConsumptionReadAttributionConflict(t *testing.T) {
	ctx, db, r, w, s := consumptionReaderFixture(t, "sqlite")
	item := videoEvidence(s.day, 1, 7, nil)
	publishConsumptionDay(t, ctx, w, s, item)
	f := ConsumptionFilter{View: "self", Start: s.day, End: s.day + 86400, Group: "total"}
	now := f.End + dailyReportCloseDelay
	old, err := r.Select(ctx, 7, f, now)
	require.NoError(t, err)
	initial := consumptionWorker{UsageReportTaskType, "owner"}
	require.NoError(t, initial.complete(ctx, s.day, consumptionTasks, []consumptionFact{videoEvidence(s.day, 1, 8, common.GetPointer(int64(10000000)))}))
	require.ErrorIs(t, r.Validate(ctx, 7, old, true), ErrConsumptionChanged)
	f.Group = "detail"
	for _, id := range []int{7, 8} {
		set, err := r.Select(ctx, id, f, now)
		require.NoError(t, err)
		page, _, err := r.Read(ctx, id, set, ConsumptionCursor{}, 1, &ConsumptionNames{})
		require.NoError(t, err)
		assert.Equal(t, id == 7, page.Calendar[0].Restricted)
		assert.Empty(t, page.Rows)
		if id == 7 {
			require.ErrorIs(t, r.Validate(ctx, id, set, true), ErrConsumptionScope)
		} else {
			require.NoError(t, r.Validate(ctx, id, set, true))
		}
	}
	var rows int64
	require.NoError(t, db.Model(&consumptionDetail{}).Count(&rows).Error)
	assert.EqualValues(t, 1, rows)
}

func TestConsumptionReadFundingEventsWithoutReport(t *testing.T) {
	db, start, end := setupBillingReportTest(t)
	ctx := t.Context()
	debit, _ := consumptionTestLog(t, start, 1, 100)
	debit.Other = `{"admin_info":{"statement_original_quota":125,"statement_snapshot":{"provider_model":"private"}}}`
	refund, _ := consumptionTestLog(t, start+86400, 2, 20)
	refund.Type = LogTypeRefund
	require.NoError(t, db.Create(&[]Log{debit, refund}).Error)
	page, err := GetLogCursorPage(ctx, 7, LogFilter{StartTimestamp: start, EndTimestamp: end, TokenID: debit.TokenId}, "start", 1, 20, 0, common.RoleCommonUser)
	require.NoError(t, err)
	require.Len(t, page.DetailRefs, 2)
	for i, ref := range page.DetailRefs {
		got, err := GetLogCursorDetail(ctx, 7, ref)
		require.NoError(t, err)
		assert.Equal(t, page.Items[i].CreatedAt, got.CreatedAt)
		assert.NotContains(t, got.Other, "private")
		if got.Type == LogTypeConsume {
			assert.EqualValues(t, 100, got.Quota)
			var projection struct {
				Facts CustomerExportRow `json:"billing_facts"`
			}
			require.NoError(t, common.UnmarshalJsonStr(got.Other, &projection))
			assert.Equal(t, "125", projection.Facts.RecordedOriginal)
		} else {
			assert.Equal(t, LogTypeRefund, got.Type)
			assert.EqualValues(t, 20, got.Quota)
		}
		_, err = GetLogCursorDetail(ctx, 8, ref)
		require.Error(t, err)
	}
}

func TestConsumptionPartialSourcesWithoutOwners(t *testing.T) {
	ctx, db, r, w, s := consumptionReaderFixture(t, "sqlite")
	publishConsumptionDay(t, ctx, w, s)
	f := ConsumptionFilter{View: "self", Start: s.day, End: s.day + 86400, Group: "total"}
	now := s.day + consumptionSupplementDelay
	set, err := r.Select(ctx, 7, f, now)
	require.NoError(t, err)
	require.NoError(t, db.Create(&BillingStatementRetention{UserId: 7, PeriodStart: naturalMonthStartAt(s.day), Status: BillingStatementRetentionPartial, Detail: BillingStatementJSON(billingStatementSourceLogWriteFailed)}).Error)
	require.NoError(t, r.Validate(ctx, 7, set, true))
	for _, user := range []int{7, 8} {
		selected, err := r.Select(ctx, user, f, now)
		require.NoError(t, err)
		assert.False(t, selected.Calendar[0].Gap)
		assert.Empty(t, selected.Calendar[0].SourceGap)
	}
}
func TestConsumptionGapsAcrossMonths(t *testing.T) {
	ctx, db, r, w, s := consumptionReaderFixture(t, "parallel")
	publishConsumptionDay(t, ctx, w, s)
	f := ConsumptionFilter{View: "self", Start: s.day, End: s.day + 2*86400, Group: "day"}
	now := f.End + dailyReportCloseDelay
	require.NoError(t, db.Create(&BillingStatementRetention{UserId: 0, PeriodStart: s.day + 86400, Status: BillingStatementRetentionPartial, Detail: BillingStatementJSON(billingStatementSourceLogsCleaned)}).Error)
	for _, actor := range []int{7, 8, 9} {
		if actor == 9 {
			f.View = "admin"
		}
		set, err := r.Select(ctx, actor, f, now)
		require.NoError(t, err)
		require.Len(t, set.Calendar, 2)
		assert.Equal(t, false, set.Calendar[0].Gap)
		assert.Equal(t, "partial", set.Calendar[1].SourceGap)
		assert.Equal(t, "not_started", set.Calendar[1].Status)
	}
}

func TestConsumptionMailSkipsRestrictedOwnersBeforeLimit(t *testing.T) {
	ctx, db, _, w, s := consumptionReaderFixture(t, "sqlite")
	prev := DB
	DB = db
	t.Cleanup(func() { DB = prev })
	publishConsumptionDay(t, ctx, w, s, videoEvidence(s.day, 1, 7, nil), videoEvidence(s.day, 2, 8, nil))
	require.NoError(t, db.Migrator().CreateTable(&ResourceAlertEpisode{}))
	require.NoError(t, db.Model(&User{}).Where("id IN ?", []int{7, 8}).Update("email", "fixture@example.test").Error)
	require.NoError(t, db.Create(&consumptionException{Day: s.day, Level: "range", Reason: "ownership", UserID: 7}).Error)
	users, err := ConsumptionMailUsers(ctx, s.day, 0, 1)
	require.NoError(t, err)
	require.Len(t, users, 1)
	assert.Equal(t, 8, users[0].Id)
}

func TestConsumptionBilledDecimals(t *testing.T) {
	ctx, _, r, w, s := consumptionReaderFixture(t, "parallel")
	start := s.day
	for i, n := range []string{"0.1", "0.2"} {
		l, _ := consumptionTestLog(t, s.day, i+1, 30)
		l.Other = `{"billing_tokens":{"p":` + n + `,"cc1h":1.6}}`
		f, err := (consumptionLogRow{Log: l}).fact(3, nil)
		require.NoError(t, err)
		publishConsumptionDay(t, ctx, w, s, *f)
		s.day += 86400
	}
	f := ConsumptionFilter{View: "self", Start: start, End: s.day, Group: "total"}
	set, err := r.Select(ctx, 7, f, s.day+dailyReportCloseDelay)
	require.NoError(t, err)
	page, _, err := r.Read(ctx, 7, set, ConsumptionCursor{}, 1, &ConsumptionNames{})
	require.NoError(t, err)
	require.Len(t, page.Rows, 1)
	assert.Equal(t, "0.3", page.Rows[0].Usage.Values["input"].String())
	assert.Equal(t, "3.2", page.Rows[0].Usage.Values["write_1h"].String())
}

func TestConsumptionUpstreamPinsIncludeSettlement(t *testing.T) {
	ctx, _, r, w, s := consumptionReaderFixture(t, "sqlite")
	item := videoEvidence(s.day, 1, 7, nil)
	item.Line.Upstream.Calls = 1
	publishConsumptionDay(t, ctx, w, s, item)
	f := ConsumptionFilter{Start: s.day, End: s.day + 86400, Group: "detail", View: "upstream", UserID: 7}
	a, err := r.Select(ctx, 9, f, f.End+dailyReportCloseDelay)
	require.NoError(t, err)
	f.UserID = 8
	b, err := r.Select(ctx, 9, f, f.End+dailyReportCloseDelay)
	require.NoError(t, err)
	item.Line.FinalQuota = testQuota(80)
	item.Line.Waiting = 0
	require.NoError(t, w.complete(ctx, s.day, consumptionTasks, []consumptionFact{item}))
	require.ErrorIs(t, r.Validate(ctx, 9, a, true), ErrConsumptionChanged)
	require.NoError(t, r.Validate(ctx, 9, b, true))
}

func TestConsumptionMissingSnapshot(t *testing.T) {
	ctx, db, r, w, s := consumptionReaderFixture(t, "sqlite")
	_, fact := consumptionTestLog(t, s.day, 1, 42)
	fact.Expression = "p"
	publishConsumptionDay(t, ctx, w, s, fact)
	f := ConsumptionFilter{View: "self", Start: s.day, End: s.day + 86400, Group: "detail"}
	sel, err := r.Select(ctx, 7, f, f.End+dailyReportCloseDelay)
	require.NoError(t, err)
	// Damage only the test detail's reference, never the price dictionary.
	require.NoError(t, db.Model(&consumptionDetail{}).Where("day=?", s.day).UpdateColumn("pricing_snapshot_id", 999999).Error)
	_, _, err = r.Read(ctx, 7, sel, ConsumptionCursor{}, 25, &ConsumptionNames{})
	require.ErrorIs(t, err, errConsumptionEvidence)
}
