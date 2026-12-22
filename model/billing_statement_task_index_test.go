package model

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestBillingStatementTaskIndexConcurrentReadAndWrite(t *testing.T) {
	db := setupBillingStatementTestDB(t)
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		var err error
		db, err = gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "tasks.db")+"?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)&_txlock=immediate"), &gorm.Config{})
		require.NoError(t, err)
		conn, err := db.DB()
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, conn.Close()) })
	}
	require.NoError(t, db.AutoMigrate(&Task{}))
	require.NoError(t, migrateBillingStatementTaskIndex(db))
	first := Task{UserId: 7, AppID: 11, TaskID: "same-id", Quota: 100}
	require.NoError(t, db.Create(&first).Error)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rows, err := db.WithContext(ctx).Model(&Task{}).Select("quota").
		Where("user_id = ? AND app_id = ? AND task_id IN ?", 7, 11, []string{"same-id"}).Rows()
	require.NoError(t, err)
	defer rows.Close()
	require.True(t, rows.Next())
	var quota int
	require.NoError(t, rows.Scan(&quota))
	assert.Equal(t, 100, quota)
	// Keep the reader open while another connection commits the same index
	// key. Context bounds a locking regression without timing assertions.
	second := first
	second.ID, second.Quota = 0, 200
	require.NoError(t, db.WithContext(ctx).Create(&second).Error)
	assert.False(t, rows.Next(), "open cursor retains its original snapshot")
	require.NoError(t, rows.Err())
	require.NoError(t, rows.Close())
	var next []int
	require.NoError(t, db.Model(&Task{}).Where("user_id = ? AND app_id = ? AND task_id = ?", 7, 11, "same-id").Order("id asc").Pluck("quota", &next).Error)
	assert.Equal(t, []int{100, 200}, next)
}
