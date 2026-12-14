package model

import (
	"context"
	"database/sql"
	"strconv"
	"time"

	"gorm.io/gorm"
)

const (
	dailyReportCoveragePageRows  = 16384
	dailyReportCoveragePageLimit = 3 * time.Second
	dailyReportCoverageReadLimit = 30 * time.Second
)

// The keyset follows idx_created_at_id even when many logs share a timestamp.
// Both projections and all ID boundaries see the same log snapshot.
const postgresDailyReportCoveragePageSQL = `
WITH page AS (
    SELECT id, created_at, type,
           CASE WHEN id <= ? THEN ` + dailyReportTupleRevision + ` ELSE 0 END AS revision
    FROM logs
    WHERE created_at >= ? AND created_at < ? AND (created_at, id) > (?, ?)
      AND id <= ? AND type IN ?
    ORDER BY created_at, id
    LIMIT ?
), coverage AS (
    SELECT COUNT(*) AS page_rows,
           COUNT(*) FILTER (WHERE id <= ? AND type IN ?) AS billing_rows,
           CAST(COALESCE(SUM(revision) FILTER (WHERE type IN ?), 0) AS bigint) AS billing_revision,
           COUNT(*) FILTER (WHERE id <= ? AND type IN ?) AS billing_previous_rows,
           COUNT(*) FILTER (WHERE id <= ?) AS usage_rows,
           CAST(COALESCE(SUM(revision), 0) AS bigint) AS usage_revision,
           COUNT(*) FILTER (WHERE id <= ?) AS usage_previous_rows
    FROM page
)
SELECT coverage.*, COALESCE(tail.created_at, 0) AS last_at, COALESCE(tail.id, 0) AS last_id
FROM coverage
LEFT JOIN (SELECT created_at, id FROM page ORDER BY created_at DESC, id DESC LIMIT 1) AS tail ON true
`

func readPostgresDailyReportCoveragePages(ctx context.Context, window dailyReportLogWindow, bounds dailyReportLogBounds) (dailyReportDateLogCoverage, error) {
	ctx, cancel := context.WithTimeout(ctx, dailyReportCoverageReadLimit)
	defer cancel()

	billingTypes := dailyReportLogTypes(DailyReportBilling)
	logTypes := billingTypes
	if bounds.includeUsage {
		logTypes = dailyReportLogTypes(DailyReportUsage)
	}
	maxID := max(window.upper, bounds.billingPrevious, bounds.usagePrevious)
	end := window.start + billingReportDaySeconds
	var coverage dailyReportDateLogCoverage
	var billingRevision, usageRevision int64
	var tx *gorm.DB
	// A restoration already owns the repeatable-read snapshot for both
	// projections. The outer comparison owns its commit and rollback.
	_, shared := ctx.Value(billingComparisonSnapshotKey{}).(*billingComparisonSnapshot)
	if shared {
		tx = usageReportLogDB(ctx)
	}
	defer func() {
		if tx != nil && !shared {
			tx.Rollback()
		}
	}()
	err := func() error {
		lastAt, lastID := window.start-1, int64(0)
		pageCtx := ctx
		for pageNumber := 1; ; pageNumber++ {
			if pageNumber > 1 {
				pageCtx = context.WithValue(ctx, dailyReportNoParkKey{}, true)
				if err := usageReportBeforeBatch(pageCtx); err != nil {
					return err
				}
			}
			var page struct {
				PageRows, LastAt, LastID     int64
				BillingRows, BillingRevision int64
				BillingPreviousRows          int64
				UsageRows, UsageRevision     int64
				UsagePreviousRows            int64
			}
			batch := context.WithValue(pageCtx, dailyReportBatchPartKey{}, pageNumber)
			err := executeObservedDailyReportBatch(batch, dailyReportCoveragePageLimit, func(sqlCtx context.Context) error {
				if tx == nil {
					tx = usageReportLogDB(ctx).WithContext(ctx).Begin(&sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
					if tx.Error != nil {
						return tx.Error
					}
				}
				return tx.WithContext(sqlCtx).Raw(postgresDailyReportCoveragePageSQL,
					window.upper, window.start, end, lastAt, lastID, maxID, logTypes, dailyReportCoveragePageRows,
					window.upper, billingTypes, billingTypes, bounds.billingPrevious, billingTypes,
					window.upper, bounds.usagePrevious).Scan(&page).Error
			})
			if err != nil {
				return err
			}
			coverage.BillingRows += page.BillingRows
			billingRevision += page.BillingRevision
			coverage.BillingPreviousRows += page.BillingPreviousRows
			coverage.UsageRows += page.UsageRows
			usageRevision += page.UsageRevision
			coverage.UsagePreviousRows += page.UsagePreviousRows
			if page.PageRows < dailyReportCoveragePageRows {
				if shared {
					return nil
				}
				err := tx.Commit().Error
				tx = nil
				return err
			}
			lastAt, lastID = page.LastAt, page.LastID
		}
	}()
	if err != nil {
		if ctx.Err() != nil {
			return dailyReportDateLogCoverage{}, ctx.Err()
		}
		return dailyReportDateLogCoverage{}, err
	}
	coverage.BillingRevision = strconv.FormatInt(billingRevision, 10)
	coverage.UsageRevision = strconv.FormatInt(usageRevision, 10)
	return coverage, nil
}
