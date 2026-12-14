package model

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

var bsvTestCounter int64

// setupBillingStatementVersionTestDB 建立独立内存库并接线版本固化迁移；
// 每个测试一个独立库，避免共享缓存命名冲突。
func setupBillingStatementVersionTestDB(t *testing.T) *gorm.DB {
	previousOptions := common.OptionMap
	common.OptionMap = map[string]string{}
	t.Cleanup(func() { common.OptionMap = previousOptions })
	previousDB, previousLogDB := DB, LOG_DB
	previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	n := atomic.AddInt64(&bsvTestCounter, 1)
	dsn := fmt.Sprintf("file:bsv_%d_%s?mode=memory&cache=shared", n, strings.ReplaceAll(t.Name(), "/", "_"))
	var db *gorm.DB
	var err error
	switch dialect := os.Getenv("TEST_BILLING_STATEMENT_DIALECT"); dialect {
	case "":
		db, err = gorm.Open(sqlite.Open(dsn), &gorm.Config{})
		require.NoError(t, err)
	case "mysql", "postgres":
		db = setupBillingStatementServerDB(t, dialect)
		databaseType := common.DatabaseTypeMySQL
		if dialect == "postgres" {
			databaseType = common.DatabaseTypePostgreSQL
		}
		common.SetDatabaseTypes(databaseType, databaseType)
	default:
		t.Fatalf("unsupported test database: %s", dialect)
	}
	initCol()
	DB, LOG_DB = db, db
	require.NoError(t, migrateBillingStatementVersionDB())

	require.NoError(t, db.AutoMigrate(&Option{}, &Log{}, &ArkPrefixCache{}, &ArkPrefixCacheHour{}))
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() {
		DB, LOG_DB = previousDB, previousLogDB
		common.SetDatabaseTypes(previousMain, previousLog)
		initCol()
		_ = sqlDB.Close()
	})
	return db
}

// markDraftPendingWithVector 将草稿置为待确认并冻结来源向量，模拟生成完成后的状态。
func markDraftPendingWithVector(t *testing.T, ctx context.Context, userId int, periodStart int64, draft *BillingStatementVersion) {
	t.Helper()
	db := DB
	require.NoError(t, db.AutoMigrate(&User{}, &Task{}, &TaskBillingDelivery{}, &BatchJob{}, &ArkPrefixCache{}, &ArkPrefixCacheHour{}, &billingReportHead{}, &billingReportGeneration{}, &billingReportObservation{}))
	require.NoError(t, db.FirstOrCreate(&User{Id: 7, Username: "fixture-admin", Role: common.RoleAdminUser, Status: common.UserStatusEnabled}).Error)
	start, last := periodStart, statementMonthEnd(periodStart)-1
	report, err := GetBillingSourceReview(ctx, userId, start, last)
	require.NoError(t, err)
	require.NoError(t, RecordBillingSourceVerification(ctx, userId, start, last, BillingSourceVerification{Fingerprint: report.Fingerprint, BackupEvidence: "backup fixture", RetentionEvidence: "retention fixture"}, 7))
	generation := report.stamp.Generation
	var existing int64
	require.NoError(t, db.Model(&billingReportHead{}).Where("start = ?", start).Count(&existing).Error)
	if existing == 0 {
		for day := start; day <= last; day += billingReportDaySeconds {
			head := billingReportHead{Start: day, Generation: common.GetUUID()}
			require.NoError(t, db.Create(&head).Error)
			require.NoError(t, db.Create(&billingReportGeneration{ID: head.Generation, Start: day, Published: true, Rows: 1}).Error)
			receipt := billingReportObservation{Maintenance: generation, Start: day, Attempt: 2, Phase: "review", Previous: head.Generation, Rows: 1,
				SnapshotAt: time.Unix(day+2*billingReportDaySeconds+dailyReportCloseDelay, 0).UnixNano(), Digest: strings.Repeat("f", 64),
				ReplayVersion: CustomerOriginalReplayVersion, DetailVersion: CustomerBillingDetailProjectionVersion, Unresolved: true}
			data := BillingDayComparison{Start: day, SnapshotAt: receipt.SnapshotAt, Previous: head.Generation, Rows: 1, Digest: receipt.Digest, ByUser: map[int]*BillingDayDifference{8: {DeliveryGaps: 1}}}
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

	}
	vec, err := SnapshotBillingStatementDependencyVector(ctx, userId, start)
	require.NoError(t, err)
	view := BillingCustomerStatement{UserId: userId, Dimension: "api_key", DataQuality: &BillingReconciliationDataQuality{Status: "complete"}}
	projection, err := FreezeBillingStatementProjection(view)
	require.NoError(t, err)
	view.Dimension = "channel"
	channel, err := FreezeBillingStatementProjection(view)
	require.NoError(t, err)
	for _, role := range []string{"summary_csv", "detail_csv"} {
		require.NoError(t, db.Create(&BillingStatementArtifact{VersionId: draft.ID, Role: role, ObjectKey: fmt.Sprintf("fixture/%d/%s", draft.ID, role), SizeBytes: 30, Sha256: strings.Repeat("a", 64)}).Error)
	}
	require.NoError(t, db.Model(draft).Updates(map[string]any{"status": BillingStatementVersionPending, "period_end_exclusive": last + 1, "summary_projection": projection, "channel_projection": channel, "integrity": `{"rows":0,"gross":0,"refund":0}`, "dependencies": vec.Dependencies, "rev_maintenance": generation}).Error)
}

func confirmationFixture(t *testing.T, id string) BillingConfirmationInput {
	t.Helper()
	v, err := GetBillingStatementVersionByDraftPublicId(t.Context(), id)
	require.NoError(t, err)
	artifacts, err := ListBillingStatementArtifacts(t.Context(), v.ID)
	require.NoError(t, err)
	return BillingConfirmationInput{Artifacts: artifacts, Explain: func(*Log, *CustomerExportRow, float64) {}}
}

func TestAcquireDraftEnforcesSingleActiveDraft(t *testing.T) {
	setupBillingStatementVersionTestDB(t)
	ctx := context.Background()

	_, d1, err := AcquireBillingStatementDraft(ctx, 1001, 1756656000, "Asia/Shanghai", 7)
	require.NoError(t, err)
	require.NotNil(t, d1)
	assert.Equal(t, BillingStatementVersionQueued, d1.Status)

	// 同客户月份第二个活动草稿必须被拒绝。
	_, _, err = AcquireBillingStatementDraft(ctx, 1001, 1756656000, "Asia/Shanghai", 7)
	assert.ErrorIs(t, err, ErrBillingStatementVersionConflict)

	// 不同客户或不同月份不受影响。
	_, d2, err := AcquireBillingStatementDraft(ctx, 1002, 1756656000, "Asia/Shanghai", 7)
	require.NoError(t, err)
	assert.NotEqual(t, d1.ID, d2.ID)
}

func TestConfirmAssignsVersionAndSwitchesCurrentPointer(t *testing.T) {
	setupBillingStatementVersionTestDB(t)
	ctx := context.Background()

	_, draft, err := AcquireBillingStatementDraft(ctx, 1001, 1756656000, "Asia/Shanghai", 7)
	require.NoError(t, err)
	markDraftPendingWithVector(t, ctx, 1001, 1756656000, draft)

	v, committed, err := ConfirmBillingStatementVersion(ctx, draft.DraftPublicId, nil, "idem-1", "qa", "", 7, confirmationFixture(t, draft.DraftPublicId))
	require.NoError(t, err)
	assert.True(t, committed)
	require.NotNil(t, v.VersionNumber)
	assert.Equal(t, 1, *v.VersionNumber)

	m, err := GetBillingStatementMonthByUserPeriod(ctx, 1001, 1756656000)
	require.NoError(t, err)
	require.NotNil(t, m.CurrentVersionId)
	assert.Equal(t, v.ID, *m.CurrentVersionId)
	assert.Nil(t, m.ActiveDraftId)

	// 幂等重试：同一草稿再确认返回同一结果，不重复发布、版本号不变。
	v2, committed2, err := ConfirmBillingStatementVersion(ctx, draft.DraftPublicId, nil, "idem-1", "qa", "", 7, confirmationFixture(t, draft.DraftPublicId))
	require.NoError(t, err)
	assert.False(t, committed2)
	assert.Equal(t, v.ID, v2.ID)
	assert.Equal(t, *v.VersionNumber, *v2.VersionNumber)
}

func TestConfirmBlockedWhenSourceChanged(t *testing.T) {
	setupBillingStatementVersionTestDB(t)
	ctx := context.Background()

	_, draft, err := AcquireBillingStatementDraft(ctx, 1001, 1756656000, "Asia/Shanghai", 7)
	require.NoError(t, err)
	markDraftPendingWithVector(t, ctx, 1001, 1756656000, draft)

	require.NoError(t, DB.Create(&Log{UserId: 1001, Type: LogTypeConsume, CreatedAt: 1756656100, Quota: 1}).Error)
	_, _, err = ConfirmBillingStatementVersion(ctx, draft.DraftPublicId, nil, "idem-1", "qa", "", 7, confirmationFixture(t, draft.DraftPublicId))
	assert.ErrorIs(t, err, ErrBillingStatementSourceIncomplete)
}

func TestConfirmBlockedWhenMaintenanceGenerationChanged(t *testing.T) {
	setupBillingStatementVersionTestDB(t)
	ctx := context.Background()

	_, draft, err := AcquireBillingStatementDraft(ctx, 1001, 1756656000, "Asia/Shanghai", 7)
	require.NoError(t, err)
	markDraftPendingWithVector(t, ctx, 1001, 1756656000, draft)

	// 进入维护再退出：代际变化，旧草稿必须失效。
	maintenance, err := BeginBillingStatementMaintenance(ctx, "repair", 7)
	require.NoError(t, err)
	_, err = EndBillingStatementMaintenance(ctx, maintenance.Generation, "verified fixture", 7)
	require.NoError(t, err)

	_, _, err = ConfirmBillingStatementVersion(ctx, draft.DraftPublicId, nil, "idem-1", "qa", "", 7, confirmationFixture(t, draft.DraftPublicId))
	assert.ErrorIs(t, err, ErrBillingStatementSourceIncomplete)
}

func TestConfirmSucceedsWithLegacySettingOff(t *testing.T) {
	setupBillingStatementVersionTestDB(t)
	ctx := context.Background()
	require.NoError(t, DB.Create(&Option{Key: "BillingStatementVersionEnabled", Value: "false"}).Error)
	_, draft, err := AcquireBillingStatementDraft(ctx, 1001, 1756656000, "Asia/Shanghai", 7)
	require.NoError(t, err)
	markDraftPendingWithVector(t, ctx, 1001, 1756656000, draft)

	version, committed, err := ConfirmBillingStatementVersion(ctx, draft.DraftPublicId, nil, "idem-1", "qa", "", 7, confirmationFixture(t, draft.DraftPublicId))
	require.NoError(t, err)
	assert.True(t, committed)
	require.NotNil(t, version.VersionNumber)
	assert.Equal(t, 1, *version.VersionNumber)
}

func TestAbandonDraftReleasesActivePointer(t *testing.T) {
	setupBillingStatementVersionTestDB(t)
	ctx := context.Background()

	_, draft, err := AcquireBillingStatementDraft(ctx, 1001, 1756656000, "Asia/Shanghai", 7)
	require.NoError(t, err)
	require.NoError(t, AbandonBillingStatementDraft(ctx, draft.DraftPublicId, 7, "test"))

	m, err := GetBillingStatementMonthByUserPeriod(ctx, 1001, 1756656000)
	require.NoError(t, err)
	assert.Nil(t, m.ActiveDraftId)

	// 放弃后可重新占用。
	_, d2, err := AcquireBillingStatementDraft(ctx, 1001, 1756656000, "Asia/Shanghai", 7)
	require.NoError(t, err)
	assert.NotEqual(t, draft.ID, d2.ID)
}

func TestTopologyFlag(t *testing.T) {
	setupBillingStatementVersionTestDB(t)
	assert.True(t, BillingStatementVersionTopologyOK()) // 同库测试内 LOG_DB == DB
}
