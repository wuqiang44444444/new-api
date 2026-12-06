package model

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUpstreamCancellationUsagePublishesWithoutChangingSettlement(t *testing.T) {
	db, start, end := setupBillingReportTest(t)
	ctx := context.Background()
	const channel = 77
	baseURL := "https://billing.example"
	require.NoError(t, db.Create(&Channel{Id: channel, Name: "upstream", BaseURL: &baseURL}).Error)
	newLog := func(id string, output int, path, status string) Log {
		return Log{UserId: 7, ChannelId: channel, TokenId: 42, ModelName: "claude-test",
			CreatedAt: start + 1, Type: LogTypeConsume, IsStream: true, RequestId: id, Quota: 11, PromptTokens: 123, CompletionTokens: output,
			Other: `{"contract_applicable":false,"group_ratio":1,"model_ratio":1,"usage_semantic":"anthropic","cache_tokens":0,"cache_creation_tokens":0,"stream_status":{"end_reason":"client_gone","response_status":"` + status + `"},"admin_info":{"usage_billing_path":"` + path + `"}}`}
	}
	rows := []Log{
		newLog("interrupted", 40, "billing-usage-anthropic-estimated", ""),
		newLog("reported", 123, "billing-usage-anthropic", "completed"),
		newLog("old-missing-id", 3, "billing-usage-anthropic-estimated", ""),
	}
	require.NoError(t, db.Create(&rows).Error)
	require.NoError(t, BuildBillingReportDay(ctx, start, "billing-test", "runner", nil, nil))
	old, oldVersion, err := ResolveBillingReport(ctx, start, end, "")
	require.NoError(t, err)
	filter := UpstreamBillingDetailFilter{Start: start, End: end, ChannelIds: []int{channel}, URLKey: baseURL}
	before, err := GetUpstreamBillingDetails(old, filter, 1, 10, false)
	require.NoError(t, err)
	require.Len(t, before.Items, 3)
	var beforeCancellation []UpstreamCancellationCandidate
	require.NoError(t, ScanUpstreamCancellations(old, filter, func(row UpstreamCancellationCandidate) error {
		beforeCancellation = append(beforeCancellation, row)
		return nil
	}))
	require.Len(t, beforeCancellation, 3)
	assert.Empty(t, beforeCancellation[0].Call.ID)
	assert.Equal(t, "reported", beforeCancellation[1].Detail.Source)

	receipt := UpstreamUsageReceiptInput{
		Candidate: UpstreamCancellationCandidate{LogID: int64(rows[0].Id), ChannelID: channel, RequestID: rows[0].RequestId, CreatedAt: start + 1,
			Call: UpstreamUsageCall{ID: "call-1", Scope: strings.Repeat("a", 64)}},
		Receipt: UpstreamUsageReceipt{Usage: UpstreamUsageTokens{InputTokens: 123, OutputTokens: 740}},
	}
	require.NoError(t, db.Create(&billingReportRebuild{Start: start, RequestedAt: 1, OriginalReplayVersion: CustomerOriginalReplayVersion, DetailProjectionVersion: CustomerBillingDetailProjectionVersion}).Error)
	inserted, err := SaveUpstreamUsageReceipts(ctx, []UpstreamUsageReceiptInput{receipt}, 10, "batch-one")
	require.NoError(t, err)
	assert.Equal(t, 1, inserted.Inserted)
	concurrent := receipt
	concurrent.Receipt.Usage.OutputTokens = 999
	inserted, err = SaveUpstreamUsageReceipts(ctx, []UpstreamUsageReceiptInput{concurrent}, 10, "batch-two")
	require.NoError(t, err)
	assert.Zero(t, inserted.Inserted)
	assert.EqualValues(t, 740, inserted.ByLog[int64(rows[0].Id)].Usage.OutputTokens)
	var queued billingReportRebuild
	require.NoError(t, db.Take(&queued).Error)
	assert.Equal(t, start, queued.Start)
	assert.Greater(t, queued.RequestedAt, int64(1))
	assert.Zero(t, queued.DetailProjectionVersion)
	assert.Zero(t, queued.OriginalReplayVersion)

	conflict := receipt
	conflict.Candidate.LogID = int64(rows[2].Id)
	conflict.Candidate.RequestID = rows[2].RequestId
	_, err = SaveUpstreamUsageReceipts(ctx, []UpstreamUsageReceiptInput{conflict}, 10, "batch-conflict")
	require.Error(t, err)

	pinnedBefore, err := GetUpstreamBillingDetails(old, filter, 1, 10, false)
	require.NoError(t, err)
	assert.Equal(t, before.Items, pinnedBefore.Items)
	states, err := UpstreamCancellationReceiptStates(ctx, []UpstreamCancellationCandidate{receipt.Candidate})
	require.NoError(t, err)
	require.Len(t, states, 1)
	assert.Equal(t, "pending", states[0].State)
	require.NoError(t, DeferDailyReportDate(ctx, start, DailyReportBilling, context.DeadlineExceeded))
	states, err = UpstreamCancellationReceiptStates(ctx, []UpstreamCancellationCandidate{receipt.Candidate})
	require.NoError(t, err)
	assert.Equal(t, "failed", states[0].State)
	assert.Equal(t, "timeout", states[0].Reason)
	require.NoError(t, db.Where("start = ?", start).Delete(&dailyReportRetry{}).Error)
	scopes, err := DailyReportScopes(ctx, start, start+4*billingReportDaySeconds, time.Now().Unix(), false)
	require.NoError(t, err)
	require.Contains(t, scopes, DailyReportScope{Start: start, Kind: DailyReportBilling})
	revisions, err := DailyReportRebuildRevisions(ctx, scopes)
	require.NoError(t, err)
	staged := WithDailyReportRebuildRevisions(StageDailyReport(ctx), revisions)
	date := time.Unix(start, 0).In(UsageAnalyticsZone()).Format(time.DateOnly)
	require.NoError(t, BuildUsageReportDay(staged, date, "billing-test", "runner", nil))
	require.NoError(t, BuildBillingReportDay(staged, start, "billing-test", "runner", nil, nil))
	require.NoError(t, PublishScheduledDailyReport(staged, scopes, "billing-test", "runner", start, revisions))
	states, err = UpstreamCancellationReceiptStates(ctx, []UpstreamCancellationCandidate{receipt.Candidate})
	require.NoError(t, err)
	assert.Equal(t, "published", states[0].State)
	current, currentVersion, err := ResolveBillingReport(ctx, start, end, "")
	require.NoError(t, err)
	require.NotEqual(t, oldVersion.Version, currentVersion.Version)
	after, err := GetUpstreamBillingDetails(current, filter, 1, 10, false)
	require.NoError(t, err)
	byRequest := make(map[string]UpstreamBillingDetailItem)
	for _, item := range after.Items {
		byRequest[item.RequestId] = item
	}
	synced := byRequest["interrupted"]
	require.NotNil(t, synced.Cancellation)
	require.NotNil(t, synced.Cancellation.Confirmed)
	assert.EqualValues(t, 740, *synced.Cancellation.Confirmed.OutputTokens)
	assert.EqualValues(t, 700, *synced.Cancellation.Delta.OutputTokens)
	assert.EqualValues(t, 40, synced.OutputTokens)
	require.NotNil(t, byRequest["old-missing-id"].Cancellation)
	assert.Nil(t, byRequest["old-missing-id"].Cancellation.Confirmed)

	summary, err := GetUpstreamSummaryPage(current, start, end, start, UpstreamSummaryPageFilter{
		Level: "url_models", ChannelID: channel, ReportURL: baseURL, Page: 1, PageSize: 10,
	})
	require.NoError(t, err)
	require.Len(t, summary.ModelRows, 1)
	usage := summary.ModelRows[0].Usage
	require.NotNil(t, usage.Cancellation)
	assert.EqualValues(t, 166, usage.OutputTokens)
	assert.EqualValues(t, 3, usage.Cancellation.Requests)
	assert.EqualValues(t, 2, usage.Cancellation.Confirmed)
	assert.EqualValues(t, 863, *usage.Cancellation.Final.OutputTokens)
	assert.EqualValues(t, 700, *usage.Cancellation.Delta.OutputTokens)
	var original Log
	require.NoError(t, db.First(&original, rows[0].Id).Error)
	assert.Equal(t, rows[0].Other, original.Other)
	assert.Equal(t, rows[0].Quota, original.Quota)
	assert.Equal(t, rows[0].CompletionTokens, original.CompletionTokens)
}

func TestUpstreamCancellationKeepsPublishedCountsAfterLogCleanup(t *testing.T) {
	db, start, end := setupBillingReportTest(t)
	ctx := context.Background()
	base := "https://provider.example"
	const channel = 78
	require.NoError(t, db.Create(&Channel{Id: channel, BaseURL: &base}).Error)
	log := Log{UserId: 7, TokenId: 42, ChannelId: channel, ModelName: "claude-test", CreatedAt: start + 1,
		Type: LogTypeConsume, IsStream: true, RequestId: "duplicate", PromptTokens: 100, CompletionTokens: 40, Quota: 3,
		Other: `{"contract_applicable":false,"group_ratio":1,"model_ratio":1,"cache_read_tokens_reported":false,"cache_write_tokens_reported":false,"stream_status":{"end_reason":"client_gone","response_status":"completed"},"admin_info":{"usage_billing_path":"billing-usage-anthropic"}}`}
	require.NoError(t, db.Create(&log).Error)
	during := log
	during.Id, during.CreatedAt, during.CompletionTokens = 0, start+billingReportDaySeconds+1, 999
	require.NoError(t, db.Create(&during).Error)
	require.NoError(t, BuildBillingReportDay(ctx, start, "billing-test", "runner", nil, nil))
	require.NoError(t, BuildBillingReportDay(ctx, start+billingReportDaySeconds, "billing-test", "runner", nil, nil))
	pinned, _, err := ResolveBillingReport(ctx, start, end, "")
	require.NoError(t, err)
	require.NoError(t, db.Delete(&Log{}, []int{log.Id, during.Id}).Error)
	filter := UpstreamBillingDetailFilter{Start: start, End: end, ChannelIds: []int{channel}, URLKey: base}
	var discovered []UpstreamCancellationCandidate
	require.NoError(t, ScanUpstreamCancellations(pinned, filter, func(row UpstreamCancellationCandidate) error {
		discovered = append(discovered, row)
		return nil
	}))
	require.Len(t, discovered, 1)
	assert.EqualValues(t, log.Id, discovered[0].LogID)
	assert.False(t, discovered[0].SourceRetained)
	assert.Equal(t, "unknown", discovered[0].Detail.Comparison())
	require.NotNil(t, discovered[0].Detail.Confirmed)
	assert.Nil(t, discovered[0].Detail.Confirmed.CacheReadTokens)
	assert.Nil(t, discovered[0].Detail.Delta.CacheWriteTokens)

	summary, err := GetUpstreamSummaryPage(pinned, start, end, start, UpstreamSummaryPageFilter{
		Level: "url_models", ChannelID: channel, ReportURL: base, Page: 1, PageSize: 10,
	})
	require.NoError(t, err)
	require.Len(t, summary.ModelRows, 1)
	usage := summary.ModelRows[0].Usage.Cancellation
	require.NotNil(t, usage)
	assert.EqualValues(t, 1, usage.Requests)
	assert.EqualValues(t, 40, *usage.Final.OutputTokens)
	assert.Nil(t, usage.Final.CacheReadTokens)
	assert.Nil(t, usage.Delta.CacheWriteTokens)
}

func TestUpstreamUsageBindingAndReceiptShareCallOwnership(t *testing.T) {
	db, day, _ := setupBillingReportTest(t)
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		sqlDB, err := db.DB()
		require.NoError(t, err)
		sqlDB.SetMaxOpenConns(1)
	}
	ctx := t.Context()
	call := UpstreamUsageCall{ID: "shared-call", Scope: strings.Repeat("a", 64), Version: 2}
	binding := UpstreamUsageBinding{LogID: 100, ChannelID: 77, RequestID: "manual-source",
		CallID: call.ID, Scope: call.Scope, Evidence: "supplier_mapping", EvidenceRef: "supplier-ticket/23", ActorID: 10}
	receipt := UpstreamUsageReceiptInput{
		Candidate: UpstreamCancellationCandidate{LogID: 101, ChannelID: 78, CreatedAt: day + 1, RequestID: "automatic-source", Call: call},
		Receipt:   UpstreamUsageReceipt{Usage: UpstreamUsageTokens{OutputTokens: 740}},
	}
	start := make(chan struct{})
	bindingResult, receiptResult := make(chan error, 1), make(chan error, 1)
	go func() {
		<-start
		_, err := SaveUpstreamUsageBindings(ctx, []UpstreamUsageBinding{binding}, "")
		bindingResult <- err
	}()
	go func() {
		<-start
		_, err := SaveUpstreamUsageReceipts(ctx, []UpstreamUsageReceiptInput{receipt}, 11, "batch-one")
		receiptResult <- err
	}()
	close(start)
	bindingErr, receiptErr := <-bindingResult, <-receiptResult

	var owner UpstreamUsageBinding
	require.NoError(t, db.Where("identity = ?", upstreamUsageIdentity(call)).Take(&owner).Error)
	if bindingErr == nil {
		require.ErrorIs(t, receiptErr, ErrUpstreamUsageBindingConflict)
		require.Equal(t, binding.LogID, owner.LogID)
		receipt.Candidate.LogID, receipt.Candidate.ChannelID, receipt.Candidate.RequestID = owner.LogID, owner.ChannelID, owner.RequestID
	} else {
		require.ErrorIs(t, bindingErr, ErrUpstreamUsageBindingConflict)
		require.NoError(t, receiptErr)
		require.Equal(t, receipt.Candidate.LogID, owner.LogID)
		binding.LogID, binding.ChannelID, binding.RequestID = owner.LogID, owner.ChannelID, owner.RequestID
		added, err := SaveUpstreamUsageBindings(ctx, []UpstreamUsageBinding{binding}, "")
		require.NoError(t, err)
		require.Equal(t, 1, added)
	}

	added, err := SaveUpstreamUsageBindings(ctx, []UpstreamUsageBinding{binding}, "")
	require.NoError(t, err)
	assert.Zero(t, added)
	saved, err := SaveUpstreamUsageReceipts(ctx, []UpstreamUsageReceiptInput{receipt}, 11, "batch-two")
	require.NoError(t, err)
	assert.EqualValues(t, 740, saved.ByLog[owner.LogID].Usage.OutputTokens)
	var receipts []UpstreamUsageReceipt
	require.NoError(t, db.Find(&receipts).Error)
	require.Len(t, receipts, 1)
	assert.Equal(t, owner.LogID, receipts[0].LogID)
	require.NoError(t, db.Take(&owner).Error)
	assert.Equal(t, binding.EvidenceRef, owner.EvidenceRef)
}

func TestUpstreamUsageBindingHonorsExistingLegacyReceipt(t *testing.T) {
	db, day, _ := setupBillingReportTest(t)
	ctx := t.Context()
	const legacyScope = "legacy-scope"
	call := UpstreamUsageCall{ID: "historic-call", Scope: strings.Repeat("b", 64), Version: 2}
	prior := UpstreamUsageReceipt{LogID: 100, ChannelID: 77, RequestID: "historic-source",
		Identity: legacyUpstreamUsageIdentity(legacyScope, call.ID), Usage: UpstreamUsageTokens{OutputTokens: 740}}
	require.NoError(t, db.Create(&prior).Error)

	binding := UpstreamUsageBinding{LogID: 101, ChannelID: 77, RequestID: "other-source",
		CallID: call.ID, Scope: call.Scope, Evidence: "supplier_mapping", EvidenceRef: "supplier-ticket/23", ActorID: 10}
	_, err := SaveUpstreamUsageBindings(ctx, []UpstreamUsageBinding{binding}, legacyScope)
	require.ErrorIs(t, err, ErrUpstreamUsageBindingConflict)
	binding.LogID, binding.RequestID = prior.LogID, prior.RequestID
	added, err := SaveUpstreamUsageBindings(ctx, []UpstreamUsageBinding{binding}, legacyScope)
	require.NoError(t, err)
	assert.Equal(t, 1, added)

	saved, err := SaveUpstreamUsageReceipts(ctx, []UpstreamUsageReceiptInput{{
		Candidate: UpstreamCancellationCandidate{LogID: prior.LogID, ChannelID: prior.ChannelID, CreatedAt: day + 1,
			RequestID: prior.RequestID, Call: call},
		Receipt: UpstreamUsageReceipt{Usage: UpstreamUsageTokens{OutputTokens: 999}}, LegacyScope: legacyScope,
	}}, 11, "batch-legacy")
	require.NoError(t, err)
	assert.Zero(t, saved.Inserted)
	assert.Equal(t, prior, saved.ByLog[prior.LogID])
}

func TestUpstreamUsageCredentialScopeSurvivesGatewaySecretRotation(t *testing.T) {
	base := UpstreamUsageBaseURL("https://provider.example")
	require.NotNil(t, base)
	original := common.CryptoSecret
	t.Cleanup(func() { common.CryptoSecret = original })
	common.CryptoSecret = "previous-gateway-secret"
	oldScope := UpstreamUsageCredentialScope(base, "current-provider-key")
	oldIdentity := upstreamUsageIdentity(UpstreamUsageCall{Scope: oldScope, ID: "call"})
	common.CryptoSecret = "rotated-gateway-secret"
	assert.Equal(t, oldScope, UpstreamUsageCredentialScope(base, "current-provider-key"))
	assert.Equal(t, oldIdentity, upstreamUsageIdentity(UpstreamUsageCall{Scope: oldScope, ID: "call"}))
	assert.NotEqual(t, oldScope, UpstreamUsageCredentialScope(base, "another-provider-key"))
}
