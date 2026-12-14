package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBillingArchiveDetailIsolation(t *testing.T) {
	c, err := newBillingDetailCodec()
	require.NoError(t, err)
	defer c.close()
	line := billingReportLine{Generation: "day", SourceID: 13, UserID: 2, TokenID: 7, LogType: LogTypeRefund, CustomerCharge: -315, OriginalExact: "19.00000000000000099", Customer: `{"quantity":"1.125"}`}
	row, err := c.encode(line)
	require.NoError(t, err)
	decoded, err := c.decode(row)
	require.NoError(t, err)
	assert.Equal(t, line, decoded)
	other := row
	other.UserID++
	_, err = c.decode(other)
	assert.ErrorIs(t, err, errArchiveIntegrity)
	other = row
	other.Size = archiveDetailLimit + 1
	_, err = c.decode(other)
	assert.ErrorIs(t, err, errArchiveIntegrity)
	row.Payload[len(row.Payload)-1] ^= 1
	_, err = c.decode(row)
	assert.ErrorIs(t, err, errArchiveIntegrity)
}

func TestBillingPausedIndexReplay(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	old := BillingStatementsPaused()
	t.Cleanup(func() { statementPause.Store(old) })
	PauseBillingStatements()
	for range 2 {
		require.NoError(t, migrateBillingStatementLogIndex(db))
	}
	require.True(t, db.Migrator().HasIndex(&Log{}, "idx_created_at_id"))
	require.True(t, db.Migrator().HasIndex(&Log{}, "idx_user_id_id"))
	require.False(t, db.Migrator().HasIndex(&Log{}, "idx_logs_user_type_token_cursor"))
	for _, at := range []int64{start - 1, start} {
		require.NoError(t, db.Create(&Log{Type: LogTypeRefund, UserId: 7, TokenId: 4, CreatedAt: at, Other: `{"admin_info":{"original_preauth_log_id":33}}`}).Error)
	}
	counts, err := scanBillingStatementRefundReferences(t.Context(), 7, 4, []int64{33, 34}, 0)
	require.NoError(t, err)
	assert.Equal(t, map[int64]int{33: 2, 34: 0}, counts)
}
