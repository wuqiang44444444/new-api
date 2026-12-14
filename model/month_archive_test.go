package model

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMonthArchiveRecovery(t *testing.T) {
	db, _, _ := setupBillingReportTest(t)
	require.NoError(t, migrateBillingStatementVersionDB())
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, "cold.sqlite")
	backup := filepath.Join(dir, "recovered.sqlite")
	now := time.Now().In(UsageAnalyticsZone())
	first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location()).AddDate(0, -5, 0)
	start, next := first.Unix(), first.AddDate(0, 1, 0).Unix()
	_, err := CopyArchiveMonth(ctx, db, path, first.AddDate(0, 2, 0).Unix(), "logs")
	require.ErrorIs(t, err, errArchiveIntegrity)
	for _, l := range []Log{
		{Id: 20, Type: LogTypeConsume, CreatedAt: next - 1, UserId: 7, TokenId: 4, Quota: 90, Other: `{"admin_info":{"test":true}}`},
		{Id: 40, Type: LogTypeRefund, CreatedAt: next, UserId: 7, TokenId: 4, Quota: 35},
		{Id: 41, Type: LogTypeConsume, CreatedAt: next, UserId: 7, TokenId: 3, Quota: 300},
		{Id: 42, Type: LogTypeConsume, CreatedAt: next, UserId: 8, TokenId: 4, Quota: 600},
	} {
		require.NoError(t, db.Create(&l).Error)
	}
	prior, err := CopyArchiveMonth(ctx, db, path, start, "logs")
	require.NoError(t, err)
	current, err := CopyArchiveMonth(ctx, db, path, next, "logs")
	require.NoError(t, err)
	require.EqualValues(t, 90, prior.Debits)
	require.EqualValues(t, 35, current.Refunds)
	require.EqualValues(t, 3, current.Events)
	_, err = CopyArchiveMonth(ctx, db, path, next, "logs")
	require.Error(t, err)
	_, err = CopyArchiveMonth(ctx, db, path, start, "billing")
	require.ErrorIs(t, err, errArchiveIntegrity)
	for day := start; day < next; day += billingReportDaySeconds {
		g := billingReportGeneration{ID: common.GetUUID(), Start: day, Published: true}
		if day+billingReportDaySeconds == next {
			g.Rows = 1
			require.NoError(t, db.Create(&billingReportLine{Generation: g.ID, SourceID: 20, UserID: 7, TokenID: 4, CreatedAt: next - 1, CustomerCharge: 90, OriginalExact: "90.00000001"}).Error)
		}
		require.NoError(t, db.Create(&g).Error)
		require.NoError(t, db.Create(&billingReportHead{Start: day, Generation: g.ID}).Error)
	}
	// The frozen version contains fields intentionally absent from API JSON.
	// Neither a new draft nor an unfinished upload belongs to this receipt.
	month := BillingStatementMonth{UserId: 7, PeriodStart: start, Timezone: "Asia/Shanghai"}
	require.NoError(t, db.Create(&month).Error)
	version := BillingStatementVersion{MonthId: month.ID, UserId: 7, PeriodStart: start, PeriodEndExclusive: next, DraftPublicId: "old", Status: BillingStatementVersionConfirmed}
	require.NoError(t, db.Create(&version).Error)
	require.NoError(t, db.Model(&month).UpdateColumn("current_version_id", version.ID).Error)
	require.NoError(t, db.Create(&BillingStatementVersion{MonthId: month.ID, UserId: 7, PeriodStart: start, PeriodEndExclusive: next, DraftPublicId: "new", Status: BillingStatementVersionPending}).Error)
	require.NoError(t, db.Create(&BillingStatementVersionLine{VersionId: version.ID, Sequence: 1, SourceLogId: 20, CreatedAt: next - 1, Quota: 90, Facts: `{"exact":"90.00000001"}`}).Error)
	require.NoError(t, db.Create(&BillingStatementArtifact{VersionId: version.ID, ObjectKey: "fixture/confirmed", Role: "detail_csv"}).Error)
	require.NoError(t, db.Create(&BillingStatementArtifact{VersionId: version.ID, ObjectKey: "fixture/staged", Role: "summary_csv", Staged: true}).Error)
	billing, err := CopyArchiveMonth(ctx, db, path, start, "billing")
	require.NoError(t, err)
	assert.EqualValues(t, 1, billing.Events)
	assert.EqualValues(t, 90, billing.Debits)
	require.NoError(t, BackupMonthArchive(ctx, path, backup))
	recovered, closeRecovered, err := openMonthArchive(backup, false)
	require.NoError(t, err)
	defer closeRecovered()
	var metadata []archiveEntry
	require.NoError(t, recovered.Where("dataset = ? AND month = ? AND kind IN ?", "billing", start, []string{"month", "version", "frozen", "artifact"}).Order("sequence").Find(&metadata).Error)
	require.Len(t, metadata, 4)
	for i, kind := range []string{"month", "version", "frozen", "artifact"} {
		require.Equal(t, kind, metadata[i].Kind)
	}
	var frozen map[string]any
	require.NoError(t, common.Unmarshal(metadata[2].Payload, &frozen))
	assert.Equal(t, `{"exact":"90.00000001"}`, frozen["facts"])
	assert.Contains(t, string(metadata[3].Payload), "fixture/confirmed")
	assert.NotContains(t, string(metadata[3].Payload), "fixture/staged")
	require.Error(t, BackupMonthArchive(ctx, path, backup))
	for _, receipt := range []ArchiveReceipt{prior, current, billing} {
		require.NoError(t, VerifyArchiveMonth(ctx, backup, receipt))
	}
	require.NoError(t, db.Create(&Log{Id: 10, CreatedAt: next - 1, UserId: 7, TokenId: 4, Quota: 12, Type: LogTypeConsume}).Error)
	pinned := []ArchiveReceipt{prior, current}
	rows, err := previewArchivedLogPage(ctx, db, backup, pinned, 7, 4, 0, 10)
	require.NoError(t, err)
	require.Len(t, rows, 3)
	assert.Equal(t, 35, rows[0].Quota)
	assert.Equal(t, 90, rows[1].Quota)
	assert.NotContains(t, rows[1].Other, "admin_info")
	assert.Equal(t, 12, rows[2].Quota)
	rows, err = previewArchivedLogPage(ctx, db, backup, pinned, 7, 4, 20, 1)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, 12, rows[0].Quota)
	_, err = previewArchivedLogPage(ctx, db, filepath.Join(dir, "missing"), pinned, 7, 4, 0, 10)
	require.ErrorIs(t, err, errArchiveIntegrity)
	damaged, closeDB, err := openMonthArchive(path, true)
	require.NoError(t, err)
	defer closeDB()
	require.NoError(t, damaged.Model(&archiveEntry{}).Where("dataset = ? AND source_id = ?", "logs", 20).Update("user_id", 8).Error)
	require.ErrorIs(t, VerifyArchiveMonth(ctx, path, prior), errArchiveIntegrity)
	require.NoError(t, VerifyArchiveMonth(ctx, path, billing))
	require.NoError(t, VerifyArchiveMonth(ctx, backup, prior))
}

func TestArchiveTaskDeliveryIdentity(t *testing.T) {
	task := Task{TaskID: "archive-task", UserId: 7, ChannelId: 21, AppID: 3}
	task.PrivateData.TokenId = 3
	task.Properties.OriginModelName = "customer-model"
	event := TaskBillingDelivery{TaskRowID: 8, Event: "adjustment", BeforeQuota: 9, AfterQuota: 2, CreatedAt: 20, DeliveredAt: 21, CompletionTokens: 75}
	l := Log{UserId: 7, TokenId: 3, ChannelId: 21, Type: LogTypeRefund, Quota: 7, CreatedAt: 20, CompletionTokens: 75, ModelName: "customer-model", Other: `{"task_id":"archive-task","task_billing_event":"adjustment"}`}
	require.True(t, archiveDeliveryMatches(&task, event, l))
	for _, o := range []string{`{"task_id":"different"}`, `{"task_billing_event":"refund"}`, "{"} {
		altered := l
		altered.Other = o
		assert.False(t, archiveDeliveryMatches(&task, event, altered))
	}
	l.CompletionTokens++
	assert.False(t, archiveDeliveryMatches(&task, event, l))
	l.CompletionTokens--
	l.TokenId++
	assert.False(t, archiveDeliveryMatches(&task, event, l))
}

func TestMonthArchiveBackupResume(t *testing.T) {
	db, _, _ := setupBillingReportTest(t)
	ctx := t.Context()
	month := time.Now().In(UsageAnalyticsZone()).AddDate(-1, 0, 0)
	start := naturalMonthStartAt(month.Unix())
	path := filepath.Join(t.TempDir(), "legacy.sqlite")
	logs := make([]Log, 129)
	for i := range logs {
		logs[i] = Log{Id: i + 1, Type: LogTypeConsume, CreatedAt: start + int64(i), UserId: 7, Quota: 1}
	}
	require.NoError(t, db.CreateInBatches(logs, 20).Error)
	a, err := CopyArchiveMonth(ctx, db, path, start, "logs")
	require.NoError(t, err)
	legacy, closeDB, err := openMonthArchive(path, true)
	require.NoError(t, err)
	require.NoError(t, legacy.Exec("DROP INDEX archive_delivery").Error)
	require.NoError(t, legacy.Exec("ALTER TABLE archive_entries DROP COLUMN task_event").Error)
	closeDB()
	require.NoError(t, VerifyArchiveMonth(ctx, path, a))
	pages := 0
	limited := WithDailyReportBatchExecutor(ctx, func(c context.Context, _ bool, run func(context.Context) error) error {
		pages++
		if pages == 2 {
			return ErrDailyReportResourcePressure
		}
		return run(c)
	})
	require.ErrorIs(t, archiveBackup(limited, path, a), ErrDailyReportResourcePressure)
	parts, err := os.ReadDir(path + ".parts")
	require.NoError(t, err)
	require.Empty(t, parts)
	require.NoError(t, archiveBackup(ctx, path, a))
	part, err := archivePartPath(path+".parts", a)
	require.NoError(t, err)
	first, err := os.Stat(part)
	require.NoError(t, err)
	require.NoError(t, archiveBackup(ctx, path, a))
	second, err := os.Stat(part)
	require.NoError(t, err)
	assert.True(t, os.SameFile(first, second))
	require.NoError(t, os.Remove(part))
	require.NoError(t, os.Link(path, part))
	require.ErrorIs(t, archiveBackup(ctx, path, a), errArchiveIntegrity)
	require.NoError(t, os.Remove(part))
	upgraded, closeDB, err := openMonthArchive(path, true)
	require.NoError(t, err)
	require.True(t, upgraded.Migrator().HasColumn(&archiveEntry{}, "TaskEvent"))
	closeDB()
	require.NoError(t, VerifyArchiveMonth(ctx, path, a))
}
