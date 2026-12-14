package model

import (
	"bytes"
	"context"
	"crypto/sha256"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Rechecks exist only for one scheduled run. They cannot be resumed as
// unpublished candidates or authorize a manual/repair request.
type scheduledRechecksKey struct{}
type comparedGuardsKey struct{}
type scheduledRechecks map[DailyReportScope]dailyReportStage

func WithScheduledReportRechecks(ctx context.Context) context.Context {
	ctx = context.WithValue(ctx, comparedGuardsKey{}, make(map[int64][]billingReviewGuard))
	return context.WithValue(ctx, scheduledRechecksKey{}, make(scheduledRechecks))
}

func rechecksFor(ctx context.Context, start int64) scheduledRechecks {
	revisions, _ := ctx.Value(dailyReportRevisionsKey{}).(map[int64]DailyReportRebuildRevision)
	rev := revisions[start]
	if (rev.RequestedAt != 0 && !rev.SourceCheck && !rev.VersionReplay) || rev.RepairKind != "" || !dailyReportStageOnly(ctx) || usageReportMainDB(ctx) != usageReportLogDB(ctx) {
		return nil
	}
	checks, _ := ctx.Value(scheduledRechecksKey{}).(scheduledRechecks)
	return checks
}

func (checks scheduledRechecks) retain(ctx context.Context, s dailyReportStage) {
	revision := dailyReportRequestRevision(ctx, s.Start)
	s.Previous = s.Generation
	s.RequestRevision = &revision
	s.RequestGeneration = &s.Generation
	s.reused = true
	checks[DailyReportScope{Start: s.Start, Kind: s.Kind}] = s
}

// Compare actual projections, including same-count edits. Source watermarks
// and dependency checks still run at the common publication boundary.
func recheckBillingDay(ctx context.Context, start int64, gate func(context.Context) error, explain BillingReportExplain) (bool, error) {
	checks := rechecksFor(ctx, start)
	if checks == nil {
		return false, nil
	}
	if gate != nil {
		ctx = context.WithValue(ctx, usageReportBatchGateKey{}, gate)
	}
	if err := usageReportBeforeBatch(ctx); err != nil {
		return false, err
	}
	var previous billingReportGeneration
	db := usageReportMainDB(ctx)
	probe, cancel := context.WithTimeout(ctx, dailyReportBatchTimeout(ctx))
	err := db.WithContext(probe).Table("billing_report_generations g").Select("g.*").Joins("JOIN billing_report_heads h ON h.generation=g.id AND h.start=g.start").Where("g.start=? AND g.published=? AND g.incomplete=? AND g.as_of>=?", start, true, false, start+86400+dailyReportCloseDelay).
		Where("NOT EXISTS (SELECT 1 FROM daily_report_stages s WHERE s.start=g.start AND s.kind=?)", DailyReportBilling).
		Limit(1).Find(&previous).Error
	cancel()
	if err != nil || previous.ID == "" || previous.HistoricalSource != "" || previous.OriginalReplayVersion != CustomerOriginalReplayVersion || previous.DetailProjectionVersion != CustomerBillingDetailProjectionVersion {
		return false, err
	}
	c := &billingDayComparison{digest: sha256.New(), recheck: &dailyReportStage{}}
	c.Start, c.ByUser = start, make(map[int]*BillingDayDifference)
	if err := admitReportComparison(ctx, start); err != nil {
		return false, err
	}
	err = withBillingComparisonSnapshot(ctx, func(snapshot context.Context, tx *gorm.DB) error {
		if err := projectBillingReportDay(snapshot, start, "", "", nil, explain, c); err != nil {
			return err
		}
		return c.validateRecheck(snapshot, tx, previous.ID)
	})
	if err != nil || c.recheck.Generation == "" {
		return false, recordDailyReportCoverageIssue(ctx, dailyReportStage{Start: start, Kind: DailyReportBilling, SourceRows: c.Rows}, err)
	}
	checks.retain(ctx, *c.recheck)
	return true, nil
}

// Projection equality cannot account for a delivery whose log is missing.
func (c *billingDayComparison) validateRecheck(ctx context.Context, tx *gorm.DB, previous string) error {
	if err := c.checkReportDependencies(ctx, tx); err != nil {
		return err
	}
	for _, u := range c.ByUser {
		if u.ArkPending || u.DeliveryGaps > 0 {
			return errDailyReportCoverageDecreased
		}
	}
	if c.Previous != previous || c.Incomplete || c.ConflictingOwners {
		return ErrBillingStatementSourceIncomplete
	}
	if len(c.missingDeliveryDays) > 0 {
		guards, _ := ctx.Value(comparedGuardsKey{}).(map[int64][]billingReviewGuard)
		for _, guard := range guards[c.Start] {
			if c.missingDeliveryUsers[guard.UserID] {
				return errBillingReviewConflict
			}
		}
	}
	return nil
}

func sameReportFacts(a, b any) (bool, error) {
	x, err := common.Marshal(a)
	if err != nil {
		return false, err
	}
	y, err := common.Marshal(b)
	return bytes.Equal(x, y), err
}

func (c *billingDayComparison) sameSummaries(ctx context.Context, db *gorm.DB, customers map[int]*billingReportCustomerBuild, upstream map[int]*billingReportUpstreamProjection, previous []billingReportUpstreamDay) (bool, error) {
	// Check guarded customers before allocating any replacement, even if
	// another customer's detail or the upstream summary also differs.
	var guards []billingReviewGuard
	if err := db.Where("start=?", c.Start).Order("user_id").Find(&guards).Error; err != nil {
		return false, err
	}
	if observed, ok := ctx.Value(comparedGuardsKey{}).(map[int64][]billingReviewGuard); ok {
		observed[c.Start] = guards
	}
	guardedGeneration := c.Previous
	if c.target != nil {
		guardedGeneration = c.target.Previous
	}
	protected := make(map[int]bool, len(guards))
	for _, g := range guards {
		user := c.ByUser[g.UserID]
		if g.ReviewedGeneration != guardedGeneration || user == nil || user.disputed() || customers[g.UserID] == nil {
			return false, errBillingReviewConflict
		}
		protected[g.UserID] = true
	}
	same := true
	for _, user := range c.ByUser {
		if user.coverageLost || user.MissingSource != 0 || user.UnreadableReference != 0 {
			return false, errDailyReportCoverageDecreased
		}
		if user.disputed() {
			same = false
		}
	}
	var count int64
	if err := db.Model(&billingReportCustomerDay{}).Where("generation=?", c.Previous).Count(&count).Error; err != nil {
		return false, err
	}
	same = same && count == int64(len(customers))
	for id, customer := range customers {
		if !same && !protected[id] {
			continue
		}
		equal, err := sameCustomerSummary(ctx, db, c.Previous, id, customer)
		if err != nil {
			return false, err
		}
		if !equal && protected[id] {
			return false, errBillingReviewConflict
		}
		same = same && equal
	}
	if !same {
		return false, nil
	}
	n := 0
	for _, p := range upstream {
		if len(p.Leaves) > 0 {
			n++
		}
	}
	if len(previous) != n {
		return false, nil
	}
	for _, row := range previous {
		if err := usageReportBeforeBatch(ctx); err != nil {
			return false, err
		}
		raw, err := dailyReportPayload(ctx, db, c.Previous, reportBillingUpstreamPayload, row.ChannelID, row.Payload)
		if err != nil {
			return false, err
		}
		var old billingReportUpstreamProjection
		if err := common.UnmarshalJsonStr(raw, &old); err != nil {
			return false, err
		}
		current := upstream[row.ChannelID]
		if current == nil || len(current.Leaves) == 0 {
			return false, nil
		}
		for _, p := range []*billingReportUpstreamProjection{&old, current} {
			p.BuiltAt = 0
			if err := sortBillingFacts(p.Leaves); err != nil {
				return false, err
			}
			if err := sortBillingFacts(p.Tasks); err != nil {
				return false, err
			}
		}
		if same, err := sameReportFacts(&old, current); err != nil || !same {
			return false, err
		}
	}
	return true, nil
}

func sameCustomerSummary(ctx context.Context, db *gorm.DB, generation string, id int, customer *billingReportCustomerBuild) (bool, error) {
	if err := usageReportBeforeBatch(ctx); err != nil {
		return false, err
	}
	var old billingReportCustomerDay
	if err := db.Where("generation=? AND user_id=?", generation, id).Limit(1).Find(&old).Error; err != nil || old.Generation == "" {
		return false, err
	}
	summary, err := common.Marshal(billingReportCustomerOverview{projectBillingReportPrice(&customer.overview), customer.lastActivityAt})
	if err != nil || string(summary) != string(old.Summary) {
		return false, err
	}
	raw, err := dailyReportPayload(ctx, db, generation, reportBillingCustomerPayload, id, old.Leaves)
	if err != nil {
		return false, err
	}
	var stored billingReportCustomerDetails
	if err := common.UnmarshalJsonStr(raw, &stored); err != nil {
		return false, err
	}
	current := billingReportCustomerDetails{projectBillingReportDimension(customer.key), projectBillingReportDimension(customer.channel)}
	for _, d := range []*billingReportCustomerDimension{&stored.Key, &stored.Channel, &current.Key, &current.Channel} {
		if err := sortBillingFacts(d.Leaves); err != nil {
			return false, err
		}
		if err := sortBillingFacts(d.Combinations); err != nil {
			return false, err
		}
	}
	if same, err := sameReportFacts(stored, current); err != nil || !same {
		return false, err
	}
	return true, nil
}

func sameUsageDay(ctx context.Context, db *gorm.DB, generation string, data map[int]*usageReportDayData, overview map[int]*usageMetricsAcc) (bool, error) {
	var count int64
	if err := db.Model(&usageReportDayRow{}).Where("generation=? AND user_id>=0", generation).Count(&count).Error; err != nil || count != int64(len(data)) {
		return false, err
	}
	for id, current := range data {
		if err := usageReportBeforeBatch(ctx); err != nil {
			return false, err
		}
		var row usageReportDayRow
		read, cancel := context.WithTimeout(ctx, dailyReportBatchTimeout(ctx))
		err := db.WithContext(read).Where("generation=? AND user_id=?", generation, id).Take(&row).Error
		cancel()
		if err != nil {
			return false, err
		}
		if acc := overview[id]; acc != nil {
			raw, err := common.Marshal(makeUsageReportMetrics(acc))
			if err != nil || string(raw) != string(row.Overview) {
				return false, err
			}
		}
		raw, err := dailyReportPayload(ctx, db, generation, reportUsagePayload, id, row.Payload)
		if err != nil {
			return false, err
		}
		var old usageReportDayData
		if err := common.UnmarshalJsonStr(raw, &old); err != nil {
			return false, err
		}
		for _, d := range []*usageReportDayData{&old, current} {
			if err := sortBillingFacts(d.Customers); err != nil {
				return false, err
			}
			if err := sortBillingFacts(d.Upstream); err != nil {
				return false, err
			}
			if err := sortBillingFacts(d.PendingRefunds); err != nil {
				return false, err
			}
		}
		if same, err := sameReportFacts(&old, current); err != nil || !same {
			return false, err
		}
	}
	return true, nil
}

// No published data or AsOf changes. The scheduler's observation time is
// reset on replacement and advances only under the publication lease.
func acknowledgeRecheck(tx *gorm.DB, s dailyReportStage) error {
	if (s.Incomplete && (s.restoration == nil || !s.restoration.partial)) || s.Previous == "" || s.Generation != s.Previous || s.RequestRevision == nil || !s.matchesRequest(*s.RequestRevision) {
		return errDailyReportSourceChanged
	}
	if s.restoration != nil {
		if err := confirmRestoredHead(tx, s); err != nil {
			return err
		}
	}
	head := tx.Model(&billingReportHead{})
	if s.Kind == DailyReportUsage {
		head = tx.Model(&usageReportDay{})
	}
	q := head.Where("start=? AND generation=?", s.Start, s.Generation).Update("checked_at", s.AsOf)
	if q.Error != nil {
		return q.Error
	}
	if q.RowsAffected != 1 {
		// MySQL counts changed rows. A second acknowledgement in the same
		// second is a no-op only when the exact generation is still current.
		if tx.Dialector.Name() == "mysql" {
			var found []int64
			if err := lockForUpdate(head).Where("checked_at=?", s.AsOf).Pluck("start", &found).Error; err != nil {
				return err
			}
			if len(found) == 1 && found[0] == s.Start {
				return nil
			}
		}
		return errDailyReportSourceChanged
	}
	return nil
}
