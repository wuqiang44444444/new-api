package model

import (
	"encoding/base64"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPostgresLogMonthRehearsal(t *testing.T) {
	db, start, last := setupBillingReportTest(t)
	partitioned, err := consumptionPartitioned(db)
	require.NoError(t, err)
	if !partitioned {
		t.Skip("requires PostgreSQL partitioning")
	}
	ctx := t.Context()
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, tx.Create(&Log{Id: 20, UserId: 7, TokenId: 77, CreatedAt: last, Type: LogTypeConsume, Quota: 110}).Error)
	require.NoError(t, tx.Create(&Log{Id: 30, UserId: 7, TokenId: 77, CreatedAt: last + 1, Type: LogTypeRefund, Quota: 10}).Error)
	require.NoError(t, tx.Create(&Log{Id: 10, UserId: 7, CreatedAt: last - 1, Type: LogTypeConsume, Quota: 3}).Error)
	inventory, err := inventoryLogMonths(tx)
	require.NoError(t, err)
	source, err := inspectLogMonthSource(tx)
	require.NoError(t, err)
	require.NoError(t, buildOfflineLogMonths(ctx, tx, inventory, source.Indexes, func(string, any) {}, false))
	require.NoError(t, compareLogCopies(tx, "logs_prior", "logs"))
	require.NoError(t, tx.SavePoint("correction").Error)
	require.NoError(t, tx.Model(&Log{}).Where("id = ?", 20).UpdateColumn("quota", 111).Error)
	require.ErrorIs(t, compareLogCopies(tx, "logs_prior", "logs"), ErrLogMonthGate)
	require.NoError(t, tx.RollbackTo("correction").Error)
	require.NoError(t, compareLogCopies(tx, "logs_prior", "logs"))
	require.NoError(t, tx.SavePoint("extra").Error)
	require.NoError(t, tx.Exec("INSERT INTO logs (id,created_at,user_id) OVERRIDING SYSTEM VALUE VALUES (20,?,8)", last+1).Error)
	require.ErrorIs(t, compareLogCopies(tx, "logs_prior", "logs"), ErrLogMonthGate)
	require.NoError(t, tx.RollbackTo("extra").Error)
	require.NoError(t, compareLogCopies(tx, "logs_prior", "logs"))
	for range 2 {
		require.NoError(t, tx.AutoMigrate(&Log{}))
		require.NoError(t, migrateBillingStatementLogIndex(tx))
	}
	row := Log{UserId: 7, CreatedAt: last + 2, Type: LogTypeConsume, Quota: 25}
	require.NoError(t, tx.Create(&row).Error)
	require.Greater(t, row.Id, 30)
	require.NoError(t, tx.SavePoint("explicit").Error)
	require.Error(t, tx.Create(&Log{Id: 20, UserId: 8, CreatedAt: last + 1}).Error)
	require.NoError(t, tx.RollbackTo("explicit").Error)
	require.NoError(t, tx.SavePoint("collision").Error)
	require.NoError(t, tx.Exec("INSERT INTO logs (id,created_at,user_id) OVERRIDING SYSTEM VALUE VALUES (20,?,8)", last+1).Error)
	prior := LOG_DB
	LOG_DB = tx
	defer func() { LOG_DB = prior }()
	// New page snapshots start their own transaction. Use the actual filtered
	// page loader on this transaction via a previously issued snapshot.
	filter := LogFilter{StartTimestamp: start, EndTimestamp: last + 10}
	raw, err := common.Marshal(struct {
		UserID int
		LogFilter
	}{7, filter})
	require.NoError(t, err)
	snapshot, err := common.Marshal(usageLogPageSnapshot{Start: start, End: last + 10, MaxID: int64(row.Id), Total: 4, Until: time.Now().Unix() + 3600})
	require.NoError(t, err)
	encrypted, err := common.EncryptShortLivedSecretForScope("usage-log-page:"+base64.RawURLEncoding.EncodeToString(common.Sha256Raw(raw)), string(snapshot))
	require.NoError(t, err)
	page, err := GetNumberedUsageLogPage(ctx, 7, filter, encrypted, 3, 1, 0, common.RoleCommonUser)
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	assert.EqualValues(t, 4, page.Total)
	assert.Equal(t, last, page.Items[0].CreatedAt)
	require.NoError(t, tx.RollbackTo("collision").Error)
	require.NoError(t, tx.Create(&Log{UserId: 7, CreatedAt: time.Unix(start, 0).AddDate(-1, 0, 0).Unix(), Type: LogTypeConsume, Quota: 5}).Error)
	var fallback int64
	require.NoError(t, tx.Table("logs_month_fallback").Count(&fallback).Error)
	require.EqualValues(t, 1, fallback)
	require.NoError(t, tx.Exec("INSERT INTO logs_prior SELECT l.* FROM logs l WHERE NOT EXISTS (SELECT 1 FROM logs_prior p WHERE p.id=l.id)").Error)
	var changes int64
	require.NoError(t, tx.Raw("SELECT COUNT(*) FROM logs l FULL JOIN logs_prior p ON p.id=l.id WHERE to_jsonb(l) IS DISTINCT FROM to_jsonb(p)").Scan(&changes).Error)
	require.Zero(t, changes)
	require.NoError(t, tx.Exec("ALTER TABLE logs RENAME TO logs_month_candidate").Error)
	require.NoError(t, tx.Exec("ALTER TABLE logs_prior RENAME TO logs").Error)
	require.NoError(t, tx.Exec("SELECT setval(pg_get_serial_sequence('logs','id'),(SELECT MAX(id) FROM logs))").Error)
	var restored Log
	require.NoError(t, tx.First(&restored, row.Id).Error)
	assert.Equal(t, row.Quota, restored.Quota)
}
