package model

import (
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

func inspectReviewGaps(db *gorm.DB, epoch int64, now time.Time, out map[string]int64) error {
	zone := UsageAnalyticsZone()
	local := now.In(zone)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, zone).Unix()
	if now.Unix() < today+dailyReportCloseDelay {
		today -= 86400
	}
	var heads []billingReportHead
	if err := db.Select("start", "generation").Where("start<?", today).Find(&heads).Error; err != nil {
		return err
	}
	days := make(map[int64]string, len(heads))
	for d := today - dailyReportLookbackSeconds; d < today; d += 86400 {
		days[d] = ""
	}
	for _, h := range heads {
		days[h.Start] = h.Generation
	}
	var seen []int64
	if err := db.Table("(SELECT start FROM usage_report_days UNION SELECT start FROM daily_report_stages UNION SELECT start FROM daily_report_retries UNION SELECT start FROM billing_report_rebuilds) d").Where("start<?", today).Pluck("start", &seen).Error; err != nil {
		return err
	}
	for _, day := range seen {
		if _, ok := days[day]; !ok {
			days[day] = ""
		}
	}
	var records []billingReportObservation
	if err := db.Table("billing_report_observations o").Select("o.start,o.phase,o.attempt,o.previous,o.unresolved,o.replay_version,o.detail_version").
		Where("o.maintenance=? AND o.attempt=(SELECT MAX(p.attempt) FROM billing_report_observations p WHERE p.maintenance=? AND p.start=o.start)", epoch, epoch).Find(&records).Error; err != nil {
		return err
	}
	latest := make(map[int64]billingReportObservation, len(records))
	for _, r := range records {
		latest[r.Start] = r
		if _, ok := days[r.Start]; !ok && r.Start < today {
			days[r.Start] = ""
		}
	}
	for day, head := range days {
		r := latest[day]
		if head == "" {
			out["missing_report_days"]++
		}
		if r.Attempt == 0 {
			out["missing_initial_days"]++
		}
		due := now.Unix() >= reportReviewAt(day)
		missing := due && (r.Attempt < 2 || r.Previous != head || r.ReplayVersion != CustomerOriginalReplayVersion || r.DetailVersion != CustomerBillingDetailProjectionVersion)
		if missing {
			out["missing_review_days"]++
		}
		if head == "" || r.Attempt == 0 || missing || r.Unresolved {
			if out["oldest_gap_day"] == 0 || day < out["oldest_gap_day"] {
				out["oldest_gap_day"] = day
			}
		}
	}
	return nil
}

// Detached months retain heads for historical reads. They cannot be
// compared with the remaining online subset or automatically replaced.
func onlineReviewHeads(db *gorm.DB) (*gorm.DB, error) {
	q := db.Table("billing_report_heads h")
	if db.Dialector.Name() != "postgres" {
		return q, nil
	}
	var installed bool
	if err := db.Raw("SELECT to_regclass('public.month_archive_routes') IS NOT NULL").Scan(&installed).Error; err != nil {
		return nil, err
	}
	if installed {
		q = q.Where("NOT EXISTS (SELECT 1 FROM month_archive_routes a WHERE a.state IN ('detached','released') AND a.month=EXTRACT(EPOCH FROM (date_trunc('month',to_timestamp(h.start) AT TIME ZONE 'Asia/Shanghai') AT TIME ZONE 'Asia/Shanghai'))::bigint)")
	}
	return q, nil
}

// A published day is its own durable request for missing evidence. Read
// metadata only, including dates outside the rolling source discovery window.
func selectPublishedReview(db *gorm.DB, epoch int64, now time.Time) (billingReportObservation, bool, error) {
	var days []struct {
		Start, AsOf, CheckedAt                                   int64
		Generation                                               string
		Attempt                                                  int
		Phase                                                    string
		Previous                                                 string
		Unresolved, StabilityRetry                               bool
		SnapshotAt                                               int64
		ReplayVersion, DetailVersion, ProtectedUsers, GuardCount int
	}
	online, err := onlineReviewHeads(db)
	if err != nil {
		return billingReportObservation{}, false, err
	}
	q := online.
		Select("h.start,h.as_of,h.checked_at,h.generation,o.attempt,o.phase,o.previous,o.unresolved,o.snapshot_at,o.stability_retry,o.replay_version,o.detail_version,o.protected_users,COALESCE(guards.total,0) AS guard_count").
		Joins("LEFT JOIN (SELECT start,COUNT(*) AS total FROM billing_review_guards GROUP BY start) guards ON guards.start=h.start").
		Joins("JOIN billing_report_generations g ON g.id=h.generation AND g.start=h.start").
		Joins("LEFT JOIN billing_report_observations o ON o.maintenance=? AND o.start=h.start AND o.attempt=(SELECT MAX(p.attempt) FROM billing_report_observations p WHERE p.maintenance=? AND p.start=h.start)", epoch, epoch).
		Where("h.start+?<=? AND g.published=? AND g.incomplete=? AND COALESCE(g.historical_source,'')=''", billingReportDaySeconds+dailyReportCloseDelay, now.Unix(), true, false).
		Where("g.original_replay_version=? AND g.detail_projection_version=?", CustomerOriginalReplayVersion, CustomerBillingDetailProjectionVersion).
		Where("NOT EXISTS (SELECT 1 FROM daily_report_stages s WHERE s.start=h.start AND s.kind=?)", DailyReportBilling).
		Where("NOT EXISTS (SELECT 1 FROM daily_report_retries r WHERE r.start=h.start AND r.kind=? AND r.release_version=?)", DailyReportBilling, billingReportReleaseVersion).
		Where("o.attempt IS NULL OR NOT EXISTS (SELECT 1 FROM billing_report_rebuilds r WHERE r.start=h.start)").
		Order("h.start ASC")
	if err := q.Scan(&days).Error; err != nil {
		return billingReportObservation{}, false, err
	}
	var recent []SystemTask
	if err := db.Select("result").Where("type=? AND status IN ?", BillingComparisonTaskType, []SystemTaskStatus{SystemTaskStatusSucceeded, SystemTaskStatusFailed}).Order("id DESC").Limit(32).Find(&recent).Error; err != nil {
		return billingReportObservation{}, false, err
	}
	type attemptKey struct {
		day   int64
		phase string
	}
	var last attemptKey
	failures := map[attemptKey]int{}
	finished := map[attemptKey]bool{}
	for _, t := range recent {
		var r BillingComparisonTaskResult
		if common.UnmarshalJsonStr(t.Result, &r) != nil || r.Day == 0 {
			continue
		}
		key := attemptKey{r.Day, r.Phase}
		if last.day == 0 {
			last = key
		}
		if r.Outcome == ComparisonSaved || r.Outcome == ComparisonEmpty {
			finished[key] = true
		}
		if !finished[key] && (r.Outcome == ComparisonFailed || r.Outcome == ComparisonDeferred) {
			failures[key]++
		}
	}
	var choice billingReportObservation
	best := 100
	for _, day := range days {
		next := billingReportObservation{Start: day.Start, Attempt: day.Attempt + 1}
		priority := 2
		switch {
		case day.Attempt == 0:
			next.Phase = "initial"
			if now.Unix() < reportReviewAt(day.Start) {
				priority = 0
			}
		case now.Unix() < reportReviewAt(day.Start) || max(day.AsOf, day.CheckedAt) < reportReviewAt(day.Start):
			continue
		case day.Phase == "initial":
			next.Phase = "review"
			priority = 1
		default:
			changed := day.Generation != day.Previous || day.ReplayVersion != CustomerOriginalReplayVersion || day.DetailVersion != CustomerBillingDetailProjectionVersion
			if !changed && !day.Unresolved {
				if day.GuardCount >= day.ProtectedUsers {
					continue
				}
			}
			if !changed && day.Unresolved && !day.StabilityRetry {
				// Back off unchanged exceptions; a new head immediately reopens the day.
				delay := time.Duration(1<<min(3, max(0, day.Attempt-2))) * 24 * time.Hour
				if now.Before(time.Unix(0, day.SnapshotAt).Add(delay)) {
					continue
				}
				priority = 3
			}
			next.Phase = "retry"
		}
		if failures[last] >= 2 {
			// Give one turn to the oldest other eligible day, then reconsider.
			priority = 0
			if last == (attemptKey{next.Start, next.Phase}) {
				priority = 4
			}
		}
		if priority < best {
			best, choice = priority, next
		}
	}
	return choice, choice.Start != 0, nil
}

// A changed source digest alone is not a projection defect. Do not queue
// disputed ownership, missing evidence or changes to protected customers.
func reviewNeedsProjection(report *BillingDayComparison, guards []billingReviewGuard) bool {
	if report.Previous == "" || report.ConflictingOwners || report.Incomplete || report.Rows == 0 {
		return false
	}
	known := make(map[int]bool, len(guards))
	for _, guard := range guards {
		known[guard.UserID] = true
	}
	repair := false
	for id, u := range report.ByUser {
		if id <= 0 || u.coverageLost || u.ArkPending || u.DeliveryGaps != 0 || u.MissingSource != 0 || u.UnreadableReference != 0 {
			return false
		}
		if u.MissingProjection > 0 || u.Changed > 0 {
			if known[id] {
				return false
			}
			repair = true
		}
	}
	return repair
}
