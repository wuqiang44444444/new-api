package model

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUpstreamUsageBindingAndReceiptShareCallOwnership(t *testing.T) {
	db, _, _ := setupBillingReportTest(t)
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
		Candidate: UpstreamCancellationCandidate{LogID: 101, ChannelID: 78, RequestID: "automatic-source", Call: call},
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
	if bindingErr == nil {
		assert.Equal(t, 1, saved) // Only the binding existed before this call.
	} else {
		assert.Zero(t, saved) // The concurrent receipt already won ownership.
	}
	var receipts []UpstreamUsageReceipt
	require.NoError(t, db.Find(&receipts).Error)
	require.Len(t, receipts, 1)
	assert.Equal(t, owner.LogID, receipts[0].LogID)
	assert.EqualValues(t, 740, receipts[0].Usage.OutputTokens)
	require.NoError(t, db.Take(&owner).Error)
	assert.Equal(t, binding.EvidenceRef, owner.EvidenceRef)
}

func TestUpstreamUsageBindingHonorsExistingLegacyReceipt(t *testing.T) {
	db, _, _ := setupBillingReportTest(t)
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
		Candidate: UpstreamCancellationCandidate{LogID: prior.LogID, ChannelID: prior.ChannelID,
			RequestID: prior.RequestID, Call: call},
		Receipt: UpstreamUsageReceipt{Usage: UpstreamUsageTokens{OutputTokens: 999}}, LegacyScope: legacyScope,
	}}, 11, "batch-legacy")
	require.NoError(t, err)
	assert.Zero(t, saved)
	var receipts []UpstreamUsageReceipt
	require.NoError(t, db.Find(&receipts).Error)
	assert.Equal(t, []UpstreamUsageReceipt{prior}, receipts)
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
