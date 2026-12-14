package model

import (
	"context"
	"database/sql"
	"errors"

	"gorm.io/gorm"
)

// BillingDatabaseHealth excludes the probe itself from live sessions. Counters
// are database-wide since StatsReset. Blocker pairs contain only backend PIDs.
type BillingDatabaseHealth struct {
	At, StatsReset, Deadlocks, Rollbacks, Conflicts, TempBytes                                                int64
	Sessions, Active, VacuumWorkers, IdleInTransaction, Aborted, OldestTransactionSeconds, OldestQuerySeconds int64
	Granted, Waiting, Exclusive, LockWaiters, LWLockWaiters, IOWaiters                                        int64
	LogLockWaits, TrackCounts, TrackActivities                                                                bool
	Blockers                                                                                                  []struct {
		WaitingPID  int `gorm:"column:waiting_pid"`
		BlockingPID int `gorm:"column:blocking_pid"`
	}
}

// InspectBillingDatabase samples PostgreSQL statistics without reading SQL text,
// taking application locks, or changing session or database settings.
func InspectBillingDatabase(ctx context.Context, db *gorm.DB) (BillingDatabaseHealth, error) {
	var h BillingDatabaseHealth
	if db == nil || db.Dialector.Name() != "postgres" {
		return h, errors.New("requires PostgreSQL")
	}
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Raw(`SELECT extract(epoch FROM now())::bigint AS at,
			coalesce(extract(epoch FROM stats_reset)::bigint,0) AS stats_reset,
			deadlocks, xact_rollback AS rollbacks, conflicts, temp_bytes,
			current_setting('log_lock_waits')='on' AS log_lock_waits,
			current_setting('track_counts')='on' AS track_counts,
			current_setting('track_activities')='on' AS track_activities
			FROM pg_stat_database WHERE datname=current_database()`).Row().Scan(
			&h.At, &h.StatsReset, &h.Deadlocks, &h.Rollbacks, &h.Conflicts, &h.TempBytes,
			&h.LogLockWaits, &h.TrackCounts, &h.TrackActivities); err != nil {
			return err
		}
		if err := tx.Raw(`WITH sessions AS (
			SELECT pid,state,xact_start,query_start,wait_event_type FROM pg_stat_activity
			WHERE datname=current_database() AND pid<>pg_backend_pid()
		), locks AS (
			SELECT granted,mode FROM pg_locks JOIN sessions USING(pid)
		)
		SELECT count(*), count(*) FILTER (WHERE state='active'),
			(SELECT count(*) FROM pg_stat_progress_vacuum WHERE datname=current_database()),
			count(*) FILTER (WHERE state='idle in transaction'),
			count(*) FILTER (WHERE state='idle in transaction (aborted)'),
			coalesce(extract(epoch FROM now()-min(xact_start)),0)::bigint,
			coalesce(extract(epoch FROM now()-(min(query_start) FILTER (WHERE state='active'))),0)::bigint,
			(SELECT count(*) FROM locks WHERE granted),
			(SELECT count(*) FROM locks WHERE NOT granted),
			(SELECT count(*) FROM locks WHERE granted AND mode='AccessExclusiveLock'),
			count(*) FILTER (WHERE wait_event_type='Lock'),
			count(*) FILTER (WHERE wait_event_type='LWLock'),
			count(*) FILTER (WHERE wait_event_type='IO')
			FROM sessions`).Row().Scan(&h.Sessions, &h.Active, &h.VacuumWorkers, &h.IdleInTransaction, &h.Aborted,
			&h.OldestTransactionSeconds, &h.OldestQuerySeconds, &h.Granted, &h.Waiting, &h.Exclusive,
			&h.LockWaiters, &h.LWLockWaiters, &h.IOWaiters); err != nil {
			return err
		}
		if h.Waiting == 0 && h.LockWaiters == 0 {
			return nil
		}
		return tx.Raw(`SELECT pid AS waiting_pid, unnest(pg_blocking_pids(pid)) AS blocking_pid
			FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock'`).Scan(&h.Blockers).Error
	}, &sql.TxOptions{ReadOnly: true})
	return h, err
}
