package model

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBillingSourceReviewBudgetAbortsWithoutPartialReport(t *testing.T) {
	for _, kind := range []string{"historical links", "monthly issues", "task facts"} {
		t.Run(kind, func(t *testing.T) {
			db := setupBillingStatementVersionTestDB(t)
			require.NoError(t, db.AutoMigrate(&Task{}))
			start, end := int64(1785513600), int64(1788191999)
			switch kind {
			case "historical links":
				require.NoError(t, db.Create(&Task{UserId: 91, AppID: 40, TaskID: "old-task", CreatedAt: start + 1}).Error)
				require.NoError(t, db.Create(&Log{UserId: 91, TokenId: 40, Type: LogTypeConsume, CreatedAt: start - 1, Quota: 10, Other: `{"task_id":"old-task"}`}).Error)
			case "monthly issues":
				require.NoError(t, db.Create(&Log{UserId: 91, TokenId: 40, Type: LogTypeConsume, CreatedAt: start + 1, Quota: 10, Other: `{"is_task":true,"model_price":0}`}).Error)
			case "task facts":
				require.NoError(t, db.Create(&Task{UserId: 91, AppID: 40, TaskID: "task", CreatedAt: start + 1}).Error)
			}
			ctx := context.Background()
			budget := 1000
			if kind == "monthly issues" {
				budget = 1500 // The source row fits; retaining its issue must fail.
			}
			report, err := getBillingSourceReview(ctx, 91, start, end, budget)
			assert.ErrorIs(t, err, ErrBillingSourceReviewBudget)
			assert.Nil(t, report, "no partial result or fingerprint may escape the budget fence")
			var audits, retention int64
			require.NoError(t, db.Model(&BillingStatementAudit{}).Count(&audits).Error)
			require.NoError(t, db.Model(&BillingStatementRetention{}).Count(&retention).Error)
			assert.Zero(t, audits)
			assert.Zero(t, retention)
			complete, err := GetBillingSourceReview(ctx, 91, start, end)
			require.NoError(t, err)
			assert.NotEmpty(t, complete.Fingerprint)
		})
	}
}

func TestBillingSourceReviewDuplicateTaskIdentityRemainsBlocking(t *testing.T) {
	db := setupBillingStatementVersionTestDB(t)
	require.NoError(t, db.AutoMigrate(&Task{}))
	start, end := int64(1785513600), int64(1788191999)
	target := 10
	for _, at := range []int64{start + 1, end + 1} {
		require.NoError(t, db.Create(&Task{UserId: 91, AppID: 40, TaskID: "duplicate", CreatedAt: at, ChannelId: 3, Quota: target, Properties: Properties{OriginModelName: "video"}, PrivateData: TaskPrivateData{TokenId: 40, AsyncBilling: &TaskAsyncBillingContext{State: TaskBillingStateSettled, TargetQuota: &target}}}).Error)
	}
	require.NoError(t, db.Create(&Log{UserId: 91, TokenId: 40, ChannelId: 3, ModelName: "video", Type: LogTypeConsume, CreatedAt: start + 2, Quota: target, Other: `{"task_id":"duplicate","model_price":1}`}).Error)
	report, err := GetBillingSourceReview(context.Background(), 91, start, end)
	require.NoError(t, err)
	assert.Equal(t, 2, report.Blockers, "an out-of-month duplicate owner must not be lost by page-scoped grouping")
}

func TestBillingSourceReviewExpandsOnlyForRelevantHistory(t *testing.T) {
	db := setupBillingStatementVersionTestDB(t)
	require.NoError(t, db.AutoMigrate(&Task{}))
	ctx := t.Context()
	const start, end = int64(1785513600), int64(1788191999)
	previous := Log{UserId: 91, TokenId: 40, ChannelId: 3, ModelName: "video", Type: LogTypeConsume, CreatedAt: start - 1, Quota: 10, Other: `{"task_id":"earlier","model_price":1}`}
	require.NoError(t, db.Create(&previous).Error)
	// A tiny allowance suffices for an empty month with no dependencies.
	empty, err := getBillingSourceReview(ctx, 91, start, end, 1000)
	require.NoError(t, err)
	assert.Zero(t, empty.Rows)
	target := 10
	task := Task{UserId: 91, AppID: 40, TaskID: "earlier", ChannelId: 3, CreatedAt: start + 1, Quota: target, Properties: Properties{OriginModelName: "video"}, PrivateData: TaskPrivateData{TokenId: 40, AsyncBilling: &TaskAsyncBillingContext{State: TaskBillingStateSettled, TargetQuota: &target}}}
	require.NoError(t, db.Create(&task).Error)
	balanced, err := GetBillingSourceReview(ctx, 91, start, end)
	require.NoError(t, err)
	assert.Zero(t, balanced.Rows)
	assert.Zero(t, balanced.Blockers)
	assert.NotEqual(t, empty.Fingerprint, balanced.Fingerprint)
	require.NoError(t, db.Delete(&previous).Error)
	missing, err := GetBillingSourceReview(ctx, 91, start, end)
	require.NoError(t, err)
	require.Equal(t, 1, missing.Blockers)
	require.Len(t, missing.Issues, 1)
	assert.Contains(t, missing.Issues[0].Reasons, "no_explicit_task_logs")
}

func TestBillingSourceReviewRestoresCrossPeriodEvidenceOrder(t *testing.T) {
	db := setupBillingStatementVersionTestDB(t)
	require.NoError(t, db.AutoMigrate(&Task{}))
	const start, end = int64(1785513600), int64(1788191999)
	target := 50
	task := Task{UserId: 91, AppID: 40, TaskID: "mixed", ChannelId: 3, CreatedAt: start - 1, Quota: target, Properties: Properties{OriginModelName: "video"}, PrivateData: TaskPrivateData{TokenId: 40, AsyncBilling: &TaskAsyncBillingContext{State: TaskBillingStateSettled, TargetQuota: &target}}}
	require.NoError(t, db.Create(&task).Error)
	var ids []int
	for _, at := range []int64{start - 1, start + 1, end + 1} {
		row := Log{UserId: 91, TokenId: 40, ChannelId: 3, ModelName: "video", Type: LogTypeConsume, CreatedAt: at, Quota: 10, Other: `{"task_id":"mixed","model_price":1}`}
		require.NoError(t, db.Create(&row).Error)
		ids = append(ids, row.Id)
	}
	// Legacy unpartitioned tables can contain undated evidence.
	require.NoError(t, db.Model(&Log{}).Where("id=?", ids[0]).UpdateColumn("created_at", nil).Error)
	report, err := GetBillingSourceReview(t.Context(), 91, start, end)
	require.NoError(t, err)
	assert.EqualValues(t, 1, report.Rows)
	assert.EqualValues(t, 10, report.NetQuota)
	require.Equal(t, 1, report.Blockers)
	for _, issue := range report.Issues {
		if issue.Kind == "task_amount" {
			assert.EqualValues(t, 30, issue.Quota)
			assert.Equal(t, ids, issue.RelatedLogIDs)
			return
		}
	}
	t.Fatal("missing task discrepancy")
}

func TestBillingSourceReviewRequiresRelevantArchive(t *testing.T) {
	db := setupBillingStatementVersionTestDB(t)
	if db.Dialector.Name() != "postgres" {
		t.Skip("PostgreSQL month routes")
	}
	require.NoError(t, db.AutoMigrate(&Task{}, &monthArchiveRoute{}))
	const start, end = int64(1785513600), int64(1788191999)
	require.NoError(t, db.Create(&monthArchiveRoute{ArchiveReceipt: ArchiveReceipt{Month: naturalMonthStartAt(start - 1), Dataset: "logs"}, State: "detached", Changed: true}).Error)
	require.NoError(t, db.Create(&Log{UserId: 91, TokenId: 40, Type: LogTypeConsume, CreatedAt: start + 1, Quota: 10, Other: `{"model_price":1}`}).Error)
	month, err := GetBillingSourceReview(t.Context(), 91, start, end)
	require.NoError(t, err)
	assert.EqualValues(t, 1, month.Rows)
	require.NoError(t, db.Create(&Task{UserId: 91, AppID: 40, TaskID: "history", CreatedAt: start + 1}).Error)
	report, err := GetBillingSourceReview(t.Context(), 91, start, end)
	assert.ErrorIs(t, err, errArchiveIntegrity)
	assert.Nil(t, report)
}
