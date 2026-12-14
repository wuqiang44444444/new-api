package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// BillingInventory contains no customer identifiers or row payloads. A matching
// inventory only establishes stability since the first observation.
type BillingInventory struct {
	LogCount, FirstLog, LastLog, Heads, HistoricalDays, CleanedScopes int64
	Tasks, Deliveries, Versions, Artifacts                            int64
	LogIdentities, ReportHeads                                        string
	Days                                                              []BillingInventoryDay
}

type BillingInventoryDay struct {
	Day                                       string
	Published, Incomplete                     bool
	ExpectedLines, StoredLines                int64
	Debits, Gross, Refunds, Returned          int64
	MissingSource, MissingProjection, Changed int64
}

func (day BillingInventoryDay) Consistent() bool {
	return day.Published && !day.Incomplete && day.ExpectedLines == day.StoredLines &&
		day.MissingSource == 0 && day.MissingProjection == 0 && day.Changed == 0
}

// InspectBillingInventory runs offline on a single consistent snapshot, without
// gateway startup, migrations, cleanup, callbacks or maintenance acquisition.
func InspectBillingInventory(ctx context.Context, db *gorm.DB, start, end int64) (*BillingInventory, error) {
	if db == nil || start <= 0 || end <= start || end-start > 366*billingReportDaySeconds ||
		(end-start)%billingReportDaySeconds != 0 || time.Unix(start, 0).In(UsageAnalyticsZone()).Format("15:04:05") != "00:00:00" {
		return nil, errors.New("invalid billing inspection range")
	}
	opts := &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
	if db.Dialector.Name() == "sqlite" {
		opts = &sql.TxOptions{Isolation: sql.LevelSerializable}
	}
	var result BillingInventory
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, entry := range []struct {
			source any
			count  *int64
		}{
			{&Task{}, &result.Tasks}, {&TaskBillingDelivery{}, &result.Deliveries}, {&BillingStatementVersion{}, &result.Versions}, {&BillingStatementArtifact{}, &result.Artifacts},
		} {
			if err := tx.Model(entry.source).Count(entry.count).Error; err != nil {
				return err
			}
		}
		if err := tx.Model(&BillingStatementRetention{}).Where("detail = ?", "source logs cleaned").Count(&result.CleanedScopes).Error; err != nil {
			return err
		}
		if err := result.scanLogIdentities(tx); err != nil {
			return err
		}
		var heads []billingReportHead
		if err := tx.Order("start").Find(&heads).Error; err != nil {
			return err
		}
		h := sha256.New()
		monthly := tx.Dialector.Name() == "postgres" && tx.Migrator().HasColumn(&billingReportLine{}, "month_start")
		byDay := make(map[int64]billingReportGeneration)
		for _, head := range heads {
			var g billingReportGeneration
			if err := tx.Where("id = ? AND start = ? AND published = ?", head.Generation, head.Start, true).Take(&g).Error; err != nil {
				return err
			}
			raw, err := common.Marshal([]any{head, g})
			if err != nil {
				return err
			}
			h.Write(raw)
			result.Heads++
			if g.HistoricalSource == dailyReportSourceMissing {
				result.HistoricalDays++
			}
			byDay[head.Start] = g
		}
		result.ReportHeads = fmt.Sprintf("%x", h.Sum(nil))
		for day := start; day < end; day += billingReportDaySeconds {
			g := byDay[day]
			record := BillingInventoryDay{Day: time.Unix(day, 0).In(UsageAnalyticsZone()).Format("2006-01-02"), Published: g.ID != "", Incomplete: g.Incomplete || g.HistoricalSource == dailyReportSourceMissing, ExpectedLines: g.Rows}
			if err := record.compareSettlementRows(tx, day, g.ID, monthly); err != nil {
				return err
			}
			result.Days = append(result.Days, record)
		}
		return ctx.Err()
	}, opts)
	if err != nil {
		return nil, err
	}
	return &result, nil
}

func (out *BillingInventory) scanLogIdentities(tx *gorm.DB) error {
	rows, err := tx.Model(&Log{}).Select("id, created_at").Order("id, created_at").Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	h := sha256.New()
	var key [16]byte
	for rows.Next() {
		var id, at int64
		if err := rows.Scan(&id, &at); err != nil {
			return err
		}
		binary.BigEndian.PutUint64(key[:8], uint64(id))
		binary.BigEndian.PutUint64(key[8:], uint64(at))
		h.Write(key[:])
		if out.LogCount == 0 || at < out.FirstLog {
			out.FirstLog = at
		}
		if out.LogCount == 0 || at > out.LastLog {
			out.LastLog = at
		}
		out.LogCount++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	out.LogIdentities = fmt.Sprintf("%x", h.Sum(nil))
	return nil
}

// Both identities are unique in the current schema. Count unmatched published
// rows independently so that deleting a source cannot hide behind an equal sum.
func (day *BillingInventoryDay) compareSettlementRows(tx *gorm.DB, start int64, generation string, monthly bool) error {
	var published struct{ Total, Settled int64 }
	if generation != "" {
		lines := tx.Model(&billingReportLine{})
		if monthly {
			lines = billingLinesForDay(lines, start)
		}
		if err := lines.Where("generation = ?", generation).
			Select("COUNT(*) AS total, COUNT(CASE WHEN fund_group <> '' THEN 1 END) AS settled").Scan(&published).Error; err != nil {
			return err
		}
	}
	day.StoredLines = published.Total
	source := customerSettlementLogs(tx.Model(&Log{})).Where("created_at >= ? AND created_at < ? AND user_id > 0 AND type IN ?", start, start+billingReportDaySeconds, []int{LogTypeConsume, LogTypeRefund}).
		Select("id, user_id, token_id, channel_id, created_at, type, request_id, quota")
	var counts struct{ Debits, Gross, Refunds, Returned, Matched, Changed int64 }
	join := "LEFT JOIN billing_report_lines AS p ON p.generation = ? AND p.source_id = s.id AND p.fund_group <> '' AND ? <> ''"
	args := []any{generation, generation}
	if monthly {
		join += " AND (p.month_start = ? OR p.month_start IS NULL OR p.month_start=0)"
		args = append(args, naturalMonthStartAt(start))
	}
	err := tx.Table("(?) AS s", source).Joins(join, args...).
		Select(`COUNT(CASE WHEN s.type=? THEN 1 END) AS debits,
 COALESCE(SUM(CASE WHEN s.type=? THEN s.quota END),0) AS gross,
 COUNT(CASE WHEN s.type=? THEN 1 END) AS refunds,
 COALESCE(SUM(CASE WHEN s.type=? THEN s.quota END),0) AS returned,
 COUNT(p.source_id) AS matched,
 COUNT(CASE WHEN p.source_id IS NULL THEN NULL
 WHEN s.user_id=p.user_id AND COALESCE(s.token_id,0)=p.token_id AND COALESCE(s.channel_id,0)=p.channel_id
 AND s.created_at=p.created_at AND s.type=p.log_type AND COALESCE(s.request_id,'')=p.request_id
 AND (CASE WHEN s.type=? THEN -s.quota ELSE s.quota END)=p.customer_charge THEN NULL ELSE 1 END) AS changed`,
			LogTypeConsume, LogTypeConsume, LogTypeRefund, LogTypeRefund, LogTypeRefund).Scan(&counts).Error
	if err != nil {
		return err
	}
	day.Debits, day.Gross, day.Refunds, day.Returned = counts.Debits, counts.Gross, counts.Refunds, counts.Returned
	day.MissingProjection = day.Debits + day.Refunds - counts.Matched
	day.MissingSource = published.Settled - counts.Matched
	day.Changed = counts.Changed
	return nil
}

// InspectBillingWorker reports aggregate progress only. A succeeded task can
// also be a pressure yield, so include committed snapshots independently.
func InspectBillingWorker(ctx context.Context, db *gorm.DB) (map[string]int64, error) {
	out := make(map[string]int64)
	opts := &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
	if db.Dialector.Name() == "sqlite" {
		opts = &sql.TxOptions{Isolation: sql.LevelSerializable}
	}
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		generation, err := billingObservationEpoch(tx)
		if err != nil {
			return err
		}
		out["observation_epoch"] = generation
		if tx.Migrator().HasTable(&CustomerExportJob{}) {
			parked, err := parkedStatementJobs(tx)
			if err != nil {
				return err
			}
			out["parked_statement_jobs"] = parked
		}
		var gaps []struct {
			PeriodStart int64
			Count       int64
			Cleaned     int64
		}
		if err := tx.Model(&BillingStatementRetention{}).Select("period_start,COUNT(*) AS count,COUNT(CASE WHEN detail=? THEN 1 END) AS cleaned", billingStatementSourceLogsCleaned).Where("status=?", BillingStatementRetentionPartial).Group("period_start").Scan(&gaps).Error; err != nil {
			return err
		}
		out["partial_retention_scopes"] = 0
		for _, gap := range gaps {
			month := "unknown"
			if gap.PeriodStart > 0 {
				month = time.Unix(gap.PeriodStart, 0).In(UsageAnalyticsZone()).Format("200601")
			}
			out["partial_retention_scopes"] += gap.Count
			out["partial_month_"+month] += gap.Count
			out["cleaned_month_"+month] += gap.Cleaned
		}
		var lastDaily SystemTask
		if err := tx.Select("created_at", "updated_at", "status").Where("type=?", UsageReportTaskType).Order("id DESC").Limit(1).Find(&lastDaily).Error; err != nil {
			return err
		}
		if lastDaily.CreatedAt > 0 {
			out["last_daily_"+string(lastDaily.Status)] = lastDaily.UpdatedAt
			out["last_daily_start"] = lastDaily.CreatedAt
		}
		var control BillingStatementMaintenance
		if err := tx.First(&control, billingStatementMaintenanceRowID).Error; err != nil {
			return err
		}
		out["maintenance_generation"] = control.Generation
		if control.Enabled {
			out["maintenance"] = control.Generation
		} else {
			out["maintenance"] = 0
		}
		handed, err := statementHandoffRecorded(tx, control.Generation)
		if err != nil {
			return err
		}
		out["statement_handoff"] = 0
		if handed && !control.Enabled {
			out["statement_handoff"] = 1
		}
		for name, status := range map[string]BillingStatementVersionStatus{"confirmed_versions": BillingStatementVersionConfirmed, "pending_versions": BillingStatementVersionPending} {
			var count int64
			if err := tx.Model(&BillingStatementVersion{}).Where("status=?", status).Count(&count).Error; err != nil {
				return err
			}
			out[name] = count
		}
		// Inspect the physical table and scheduler from this same snapshot.
		// Do not infer a completed cutover from an application heartbeat.
		partitioned, err := managedLogParent(tx)
		if err != nil {
			return err
		}
		out["partitioned_logs"] = 0
		if partitioned {
			out["partitioned_logs"] = 1
		}
		if tx.Dialector.Name() == "postgres" {
			billing, err := managedBillingParent(tx)
			if err != nil {
				return err
			}
			out["partitioned_billing_lines"] = 0
			if billing {
				out["partitioned_billing_lines"] = 1
				if partitioned {
					cutoff := time.Unix(naturalMonthStartAt(time.Now().Unix()), 0).In(UsageAnalyticsZone()).AddDate(0, -3, 0).Unix()
					var due struct{ Logs, Billing bool }
					if err := tx.Raw("SELECT EXISTS(SELECT FROM logs WHERE created_at<?) AS logs, EXISTS(SELECT FROM billing_report_lines WHERE month_start<?) AS billing", cutoff, cutoff).Scan(&due).Error; err != nil {
						return err
					}
					out["archive_cutoff"] = cutoff
					out["expired_logs_present"], out["expired_billing_present"] = 0, 0
					if due.Logs {
						out["expired_logs_present"] = 1
					}
					if due.Billing {
						out["expired_billing_present"] = 1
					}
				}
			}
			var copying bool
			if err := tx.Raw("SELECT to_regclass('public.billing_copy_progress') IS NOT NULL").Scan(&copying).Error; err != nil {
				return err
			}
			if copying {
				var c billingCopyCursor
				if err := tx.Table("billing_copy_progress").Select("total,dirty").Where("id=1").Take(&c).Error; err != nil {
					return err
				}
				out["billing_copy_rows"] = c.Total
				if c.Dirty {
					out["billing_copy_invalidated"] = 1
				}
			}
		}
		var activeCleanup int64
		if err := tx.Model(&SystemTask{}).Where("type = ? AND status IN ?", SystemTaskTypeLogCleanup, activeSystemTaskStatuses()).Count(&activeCleanup).Error; err != nil {
			return err
		}
		out["log_cleanup_pending_or_running"] = activeCleanup
		var lease SystemTaskLock
		if err := tx.Select("updated_at", "locked_until").Where("type = ?", BillingComparisonTaskType).Limit(1).Find(&lease).Error; err != nil {
			return err
		}
		out["lease_heartbeat"], out["lease_until"] = lease.UpdatedAt, lease.LockedUntil
		var last SystemTask
		if err := tx.Select("created_at", "updated_at").Where("type = ?", BillingComparisonTaskType).Order("id DESC").Limit(1).Find(&last).Error; err != nil {
			return err
		}
		out["latest_task_created"] = last.CreatedAt
		// Old successful scheduler rows may have no business outcome. Keep
		// them distinct from genuine no-work runs and completed observations.
		var recent []SystemTask
		if err := tx.Select("result").Where("type = ? AND status IN ?", BillingComparisonTaskType, []SystemTaskStatus{SystemTaskStatusSucceeded, SystemTaskStatusFailed}).Order("id DESC").Limit(20).Find(&recent).Error; err != nil {
			return err
		}
		for _, task := range recent {
			var result BillingComparisonTaskResult
			if common.UnmarshalJsonStr(task.Result, &result) == nil {
				switch result.Outcome {
				case ComparisonSaved, ComparisonDraft, ComparisonEmpty, ComparisonDeferred, ComparisonIdle, ComparisonInactive, ComparisonFailed:
					out["recent_"+string(result.Outcome)]++
					continue
				}
			}
			out["recent_unknown"]++
		}
		var expired int64
		if err := tx.Model(&SystemTask{}).Where("type = ? AND status = ? AND error = ?", BillingComparisonTaskType, SystemTaskStatusFailed, "task lease expired").Count(&expired).Error; err != nil {
			return err
		}
		out["failed_lease_expired"] = expired
		var history []billingReportObservation
		now := time.Now()
		if err := tx.Select("start", "attempt", "phase", "unresolved", "snapshot_at", "rows", "previous", "digest").Where("maintenance = ? AND start >= ?", generation, now.Unix()-dailyReportLookbackSeconds-2*billingReportDaySeconds).Order("start,attempt").Find(&history).Error; err != nil {
			return err
		}
		if err := inspectReviewGaps(tx, generation, now, out); err != nil {
			return err
		}
		due, ok := nextBillingObservation(now, history)
		if !BillingStatementsPaused() && generation > 0 {
			next, ready, err := selectPublishedReview(tx, generation, now)
			if err != nil {
				return err
			}
			due, ok = next, ready
		}
		if ok && generation > 0 {
			out["next_due_day"] = due.Start
			out["next_due_attempt"] = int64(due.Attempt)
		}
		out["reviewed_nonempty_days"], out["reviewed_rows"] = 0, 0
		// A single empty date may produce many unresolved observations.
		// Count only its last attempt in the worker's lookback window.
		out["latest_unresolved_empty_days"], out["latest_unresolved_nonempty_days"] = 0, 0
		for i, entry := range history {
			if entry.Unresolved && (i+1 == len(history) || history[i+1].Start != entry.Start) {
				if entry.Rows == 0 {
					out["latest_unresolved_empty_days"]++
				} else {
					out["latest_unresolved_nonempty_days"]++
				}
			}
			if entry.Rows <= 0 || entry.Phase != "review" || entry.Attempt != 2 || entry.Unresolved || i == 0 {
				continue
			}
			prior := history[i-1]
			if prior.Start == entry.Start && prior.Attempt == 1 && prior.Phase == "initial" && prior.SnapshotAt < entry.SnapshotAt && prior.Digest == entry.Digest && prior.Rows == entry.Rows && entry.Previous != "" && prior.Previous == entry.Previous {
				out["reviewed_nonempty_days"]++
				out["reviewed_rows"] += entry.Rows
			}
		}
		var progress struct{ Total, Unresolved, Latest, Initial, Reviewed, Empty, Populated, EvidenceBytes int64 }
		if err := tx.Model(&billingReportObservation{}).Select(`COUNT(*) AS total, COUNT(CASE WHEN unresolved THEN 1 END) AS unresolved,
 COUNT(CASE WHEN phase='initial' THEN 1 END) AS initial,
 COUNT(CASE WHEN phase='review' THEN 1 END) AS reviewed,
 COUNT(CASE WHEN rows=0 THEN 1 END) AS empty,
 COUNT(CASE WHEN rows>0 THEN 1 END) AS populated,
 COALESCE(SUM(LENGTH(evidence)),0) AS evidence_bytes, COALESCE(MAX(snapshot_at),0) AS latest`).Where("maintenance = ?", generation).Scan(&progress).Error; err != nil {
			return err
		}
		out["evidence_bytes"] = progress.EvidenceBytes
		out["observations"], out["unresolved"], out["last_snapshot"] = progress.Total, progress.Unresolved, progress.Latest
		out["initial"], out["review"], out["empty"], out["populated"] = progress.Initial, progress.Reviewed, progress.Empty, progress.Populated
		// Show the last few nonempty snapshots without individual identifiers.
		var observed []billingReportObservation
		if err := tx.Where("maintenance = ? AND rows > 0", generation).Order("snapshot_at DESC").Limit(6).Find(&observed).Error; err != nil {
			return err
		}
		for _, entry := range observed {
			var r BillingDayComparison
			if entry.EvidenceHash != fmt.Sprintf("%x", sha256.Sum256([]byte(entry.Evidence))) || common.UnmarshalJsonStr(string(entry.Evidence), &r) != nil || r.SnapshotAt != entry.SnapshotAt || r.Start != entry.Start || r.Rows != entry.Rows || r.Digest != entry.Digest {
				return ErrBillingStatementSourceIncomplete
			}
			prefix := time.Unix(entry.Start, 0).In(UsageAnalyticsZone()).Format(time.DateOnly) + fmt.Sprintf("_%d_", entry.Attempt)
			out[prefix+"rows"] = r.Rows
			for _, diff := range r.ByUser {
				if diff == nil {
					return ErrBillingStatementSourceIncomplete
				}
				out[prefix+"gross"] += diff.Gross
				if diff.disputed() {
					out[prefix+"disputed"]++
				}
			}
		}
		var guards int64
		if err := tx.Model(&billingReviewGuard{}).Count(&guards).Error; err != nil {
			return err
		}
		out["protected_scopes"] = guards
		// Compare the startup health warning to the latest retention pass.
		var cleanup SystemTask
		if err := tx.Select("updated_at", "status").Where("type = ?", SystemTaskTypeTaskRequestEvidenceRetention).Order("id DESC").Limit(1).Find(&cleanup).Error; err != nil {
			return err
		}
		out["evidence_cleanup_updated_at"] = cleanup.UpdatedAt
		if cleanup.Status == SystemTaskStatusSucceeded {
			out["evidence_cleanup_succeeded"] = 1
		}
		var statuses []struct {
			Status string
			Total  int64
		}
		if err := tx.Model(&SystemTask{}).Select("status, COUNT(*) AS total").Where("type = ?", BillingComparisonTaskType).Group("status").Scan(&statuses).Error; err != nil {
			return err
		}
		for _, s := range statuses {
			switch SystemTaskStatus(s.Status) {
			case SystemTaskStatusFailed, SystemTaskStatusPending, SystemTaskStatusRunning, SystemTaskStatusSucceeded:
				out[s.Status] = s.Total
			}
		}
		return nil
	}, opts)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// InspectStatementHandoffHeads separates pre-handoff pointers from normal
// publications made after restart. The prior digest uses the inventory format.
func InspectStatementHandoffHeads(ctx context.Context, db *gorm.DB) (map[string]any, error) {
	out := map[string]any{}
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var end BillingStatementAudit
		if err := tx.Where("action=? AND actor_id=0 AND reason=?", "maintenance_end", statementHandoffReason).Order("id desc").Take(&end).Error; err != nil {
			return err
		}
		var heads []billingReportHead
		if err := tx.Order("start").Find(&heads).Error; err != nil {
			return err
		}
		h := sha256.New()
		previous := 0
		added := make(map[string]int64)
		for _, head := range heads {
			var g billingReportGeneration
			if err := tx.Where("id=? AND start=? AND published=?", head.Generation, head.Start, true).Take(&g).Error; err != nil {
				return err
			}
			if g.CreatedAt >= end.CreatedAt {
				added[time.Unix(head.Start, 0).In(UsageAnalyticsZone()).Format(time.DateOnly)] = g.Rows
				continue
			}
			raw, err := common.Marshal([]any{head, g})
			if err != nil {
				return err
			}
			h.Write(raw)
			previous++
		}
		out["handoff_at"] = end.CreatedAt
		out["prior_count"] = previous
		out["prior_digest"] = fmt.Sprintf("%x", h.Sum(nil))
		out["published_since_handoff"] = added
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	return out, err
}
