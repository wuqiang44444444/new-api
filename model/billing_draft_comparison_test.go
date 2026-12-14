package model

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBillingDraftComparison(t *testing.T) {
	db, start, last := setupBillingReportTest(t)
	ctx := t.Context()
	require.NoError(t, db.AutoMigrate(&ArkPrefixCache{}, &ArkPrefixCacheHour{}))
	require.NoError(t, migrateBillingStatementVersionDB())
	original := Log{UserId: 7, ChannelId: 21, TokenId: 4, CreatedAt: start - 1, Type: LogTypeConsume, Quota: 87, ModelName: "fixture", RequestId: "original",
		Other: `{"contract_applicable":false,"statement_snapshot":{"snapshot_version":1,"billing_mode":"per_second","provider_model":"v","customer_model":"fixture","group_ratio":0.87},"group_ratio":0.87,"admin_info":{"statement_original_quota":100}}`}
	require.NoError(t, db.Create(&original).Error)
	refund := Log{UserId: 7, ChannelId: 21, TokenId: 4, CreatedAt: start, Type: LogTypeRefund, Quota: 87, ModelName: "fixture", RequestId: "refund", Other: fmt.Sprintf(`{"admin_info":{"original_preauth_log_id":%d}}`, original.Id)}
	require.NoError(t, db.Create(&refund).Error)
	month := BillingStatementMonth{UserId: 7, PeriodStart: start, Timezone: "Asia/Shanghai"}
	require.NoError(t, db.Create(&month).Error)
	version := BillingStatementVersion{MonthId: month.ID, UserId: 7, PeriodStart: start, PeriodEndExclusive: last + 1, Timezone: month.Timezone, DraftPublicId: "pending", Status: BillingStatementVersionPending, ParserVersion: BillingStatementParserVersion,
		Integrity: `{"rows":1,"gross":0,"refund":87}`}
	require.NoError(t, db.Create(&User{Id: 9, Username: "draft-admin", AffCode: "draftadmin", Role: common.RoleAdminUser, Status: common.UserStatusEnabled}).Error)
	version.CreatedBy = 9
	view := BillingCustomerStatement{UserId: 7, Dimension: "api_key", Summary: BillingReconciliationUsage{RefundQuota: 87, NetQuota: -87}}
	var err error
	version.SummaryProjection, err = FreezeBillingStatementProjection(view)
	require.NoError(t, err)
	view.Dimension = "channel"
	version.ChannelProjection, err = FreezeBillingStatementProjection(view)
	require.NoError(t, err)
	require.NoError(t, db.Create(&version).Error)
	require.NoError(t, db.Model(&month).Update("active_draft_id", version.ID).Error)
	for _, role := range []string{"summary_csv", "detail_csv"} {
		require.NoError(t, db.Create(&BillingStatementArtifact{VersionId: version.ID, Role: role, ObjectKey: "test/" + role, SizeBytes: 20, Sha256: strings.Repeat("a", 64), LineCount: 1}).Error)
	}
	policy := BillingStatementReadPolicy{ObserveFact: func(line BillingStatementVersionLine, _ *Log) error {
		line.VersionId = version.ID
		return db.Create(&line).Error
	}}
	require.NoError(t, scanBillingStatementFacts(ctx, db.Model(&Log{}).Where("id = ?", refund.Id), policy, func(billingReconciliationLog, parsedBillingReconciliationLog) error { return nil }))
	prior := BillingStatementsPaused()
	t.Cleanup(func() { statementPause.Store(prior) })
	PauseBillingStatements()
	generation, err := recordStatementPause(ctx, db, common.GetTimestamp())
	require.NoError(t, err)
	before, err := compareBillingDraft(ctx, generation, version.ID, nil)
	require.NoError(t, err)
	assert.EqualValues(t, (last+1-start)/billingReportDaySeconds, before.MissingDays)
	assert.Zero(t, before.ChangedLines)
	assert.False(t, before.ArtifactConflict)
	assert.Zero(t, before.RefundConflicts)
	assert.EqualValues(t, 87, before.Returned)
	// A scoped dispute for another customer must not become this user's dispute.
	for day := start; day <= last; day += billingReportDaySeconds {
		head := billingReportHead{Start: day, Generation: common.GetUUID()}
		require.NoError(t, db.Create(&head).Error)
		require.NoError(t, db.Create(&billingReportGeneration{ID: head.Generation, Start: day, Published: true, Rows: 1}).Error)
		receipt := billingReportObservation{Maintenance: generation, Start: day, Attempt: 2, Phase: "review", Previous: head.Generation, Rows: 1,
			SnapshotAt: time.Unix(day+2*billingReportDaySeconds+dailyReportCloseDelay, 0).UnixNano(), Digest: strings.Repeat("f", 64),
			ReplayVersion: CustomerOriginalReplayVersion, DetailVersion: CustomerBillingDetailProjectionVersion, Unresolved: true}
		data := BillingDayComparison{Start: day, SnapshotAt: receipt.SnapshotAt, Previous: head.Generation, Rows: 1, Digest: receipt.Digest, ByUser: map[int]*BillingDayDifference{8: {DeliveryGaps: 1}}}
		if day == start {
			data.ByUser[7] = &BillingDayDifference{Refunds: 1, Returned: 87}
		}
		raw, err := common.Marshal(data)
		require.NoError(t, err)
		receipt.EvidenceHash = fmt.Sprintf("%x", sha256.Sum256(raw))
		receipt.Evidence = BillingStatementJSON(raw)
		initial := receipt
		initial.Attempt, initial.Phase, initial.SnapshotAt = 1, "initial", receipt.SnapshotAt-int64(24*time.Hour)
		data.SnapshotAt = initial.SnapshotAt
		first, err := common.Marshal(data)
		require.NoError(t, err)
		initial.Evidence, initial.EvidenceHash = BillingStatementJSON(first), fmt.Sprintf("%x", sha256.Sum256(first))
		require.NoError(t, db.Create(&initial).Error)
		require.NoError(t, db.Create(&receipt).Error)
	}
	complete, err := compareBillingDraft(ctx, generation, version.ID, nil)
	require.NoError(t, err)
	assert.Zero(t, complete.MissingDays)
	assert.Zero(t, complete.PendingDays)
	assert.False(t, complete.ActorUnavailable)
	assert.False(t, complete.ProjectionConflict)
	assert.False(t, complete.DailyConflict)
	assert.True(t, before.DailyConflict)
	assert.NotEqual(t, before.Manifest, complete.Manifest)
	// Preserve month totals but shift the refund across daily boundaries.
	require.NoError(t, db.Model(&refund).UpdateColumn("created_at", start+billingReportDaySeconds).Error)
	shifted, err := compareBillingDraft(ctx, generation, version.ID, nil)
	require.NoError(t, err)
	assert.True(t, shifted.DailyConflict)
	assert.Equal(t, complete.Returned, shifted.Returned)
	require.NoError(t, db.Model(&refund).UpdateColumn("created_at", start).Error)
	require.NoError(t, db.Model(&billingReportHead{}).Where("start = ?", start).Update("generation", common.GetUUID()).Error)
	switched, err := compareBillingDraft(ctx, generation, version.ID, nil)
	require.NoError(t, err)
	assert.Equal(t, 1, switched.PendingDays)
	assert.NotEqual(t, complete.Manifest, switched.Manifest)
	duplicate := refund
	duplicate.Id, duplicate.CreatedAt, duplicate.RequestId = 0, last+1, "following-period"
	require.NoError(t, db.Create(&duplicate).Error)
	require.NoError(t, db.Model(&BillingStatementArtifact{}).Where("version_id = ? AND role = ?", version.ID, "detail_csv").UpdateColumn("sha256", strings.Repeat("b", 64)).Error)
	require.NoError(t, db.Create(&BillingStatementAudit{Action: "review_source_issue", ActorId: 9, Reason: "fixture", IdempotencyKey: billingSourceReviewKey(7, start)}).Error)
	require.NoError(t, db.Model(&User{}).Where("id = ?", 9).UpdateColumn("status", common.UserStatusDisabled).Error)
	require.NoError(t, db.Model(&BillingStatementVersion{}).Where("id = ?", version.ID).UpdateColumn("channel_projection", version.SummaryProjection).Error)
	changed, err := compareBillingDraft(ctx, generation, version.ID, nil)
	require.NoError(t, err)
	assert.Equal(t, before.Returned, changed.Returned)
	assert.EqualValues(t, 1, changed.RefundConflicts)
	assert.EqualValues(t, 1, changed.ChangedLines)
	assert.True(t, changed.ActorUnavailable)
	assert.True(t, changed.ProjectionConflict)
	assert.NotEqual(t, complete.DraftDigest, changed.DraftDigest)
	assert.NotEqual(t, complete.Source, changed.Source)
	assert.NotEqual(t, complete.Decisions, changed.Decisions)
	assert.NotEqual(t, complete.Artifacts, changed.Artifacts)
	require.NoError(t, db.Create(&SystemTaskLock{Type: BillingComparisonTaskType, TaskID: "compare", LockedBy: "runner", LockedUntil: common.GetTimestamp() + 60}).Error)
	for _, expected := range []BillingComparisonOutcome{ComparisonDraft, ComparisonIdle} {
		outcome, err := compareNextPausedDraft(ctx, db, "compare", "runner", generation, time.Now(), nil)
		require.NoError(t, err)
		assert.Equal(t, expected, outcome)
	}
	var checks []billingDraftComparison
	require.NoError(t, db.Find(&checks).Error)
	require.Len(t, checks, 1)
	assert.Equal(t, changed.Source, checks[0].Source)
	var kept BillingStatementVersion
	require.NoError(t, db.First(&kept, version.ID).Error)
	assert.Equal(t, BillingStatementVersionPending, kept.Status)
	for _, attempt := range []int{1, 2} {
		var original billingReportObservation
		require.NoError(t, db.Where("start = ? AND attempt = ?", start, attempt).First(&original).Error)
		row := db.Model(&billingReportObservation{}).Where("start = ? AND attempt = ?", start, attempt)
		require.NoError(t, row.UpdateColumn("evidence", "{}").Error)
		broken, err := compareBillingDraft(ctx, generation, version.ID, nil)
		require.ErrorIs(t, err, ErrBillingStatementSourceIncomplete)
		assert.Nil(t, broken)
		require.NoError(t, row.UpdateColumn("evidence", original.Evidence).Error)
	}
}
