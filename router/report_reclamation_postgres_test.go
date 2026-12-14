//go:build reportbench && !yuan_gateway_local_dev

package router

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Runs only after the isolated report fixture has verified the cutover.
// Both disposable layouts start with the exact same rows and indexes.
func measureBillingReclamation(t *testing.T, db *gorm.DB, history int64) {
	for _, stmt := range []string{
		"CREATE TABLE reclaim_rows (LIKE billing_report_lines INCLUDING ALL)",
		"CREATE TABLE reclaim_parent (LIKE billing_report_lines INCLUDING ALL) PARTITION BY RANGE(month_start)",
		"CREATE TABLE reclaim_one PARTITION OF reclaim_parent FOR VALUES FROM (MINVALUE) TO (MAXVALUE)",
	} {
		require.NoError(t, db.Exec(stmt).Error)
	}
	for _, name := range []string{"reclaim_rows", "reclaim_parent"} {
		result := db.Exec("INSERT INTO " + name + " SELECT * FROM billing_report_lines")
		require.NoError(t, result.Error)
		require.Equal(t, history, result.RowsAffected)
		require.NoError(t, db.Exec("VACUUM (ANALYZE) "+name).Error)
	}
	const counters = "SELECT pg_wal_lsn_diff(pg_current_wal_insert_lsn(),'0/0')::bigint AS wal, num_timed+num_requested AS checkpoints FROM pg_stat_checkpointer"
	for _, mode := range []string{"delete", "detach"} {
		var before, after struct{ Wal, Checkpoints int64 }
		require.NoError(t, db.Raw(counters).Scan(&before).Error)
		started := time.Now()
		if mode == "delete" {
			var deleted int64
			for deleted < history {
				result := db.Exec("DELETE FROM reclaim_rows WHERE ctid IN (SELECT ctid FROM reclaim_rows ORDER BY generation,source_id,month_start LIMIT 1000)")
				require.NoError(t, result.Error)
				require.Positive(t, result.RowsAffected)
				deleted += result.RowsAffected
				<-time.After(10 * time.Millisecond)
			}
			require.Equal(t, history, deleted)
			require.NoError(t, db.Exec("VACUUM (ANALYZE) reclaim_rows").Error)
		} else {
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				if err := tx.Exec("LOCK TABLE reclaim_parent IN ACCESS EXCLUSIVE MODE NOWAIT").Error; err != nil {
					return err
				}
				return tx.Exec("ALTER TABLE reclaim_parent DETACH PARTITION reclaim_one").Error
			}))
			var preserved int64
			require.NoError(t, db.Table("reclaim_one").Count(&preserved).Error)
			require.Equal(t, history, preserved)
			require.NoError(t, db.Exec("DROP TABLE reclaim_one").Error)
		}
		require.NoError(t, db.Raw(counters).Scan(&after).Error)
		t.Logf("round=%s rows=%d elapsed_ms=%d wal_bytes=%d checkpoints=%d", mode, history, time.Since(started).Milliseconds(), after.Wal-before.Wal, after.Checkpoints-before.Checkpoints)
	}
	for _, name := range []string{"reclaim_rows", "reclaim_parent", "billing_report_lines", "billing_report_lines_prior"} {
		var rows int64
		require.NoError(t, db.Table(name).Count(&rows).Error)
		if name == "reclaim_rows" || name == "reclaim_parent" {
			assert.Zero(t, rows)
		} else {
			assert.Equal(t, history, rows)
		}
	}
}
