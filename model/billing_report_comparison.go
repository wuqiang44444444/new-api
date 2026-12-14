package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"hash"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// BillingDayComparison is evidence about recorded logs only. It cannot be
// published or used as an attestation of completeness for confirmation.
type BillingDayComparison struct {
	Start, SnapshotAt int64
	// Maximum visible ID in this day. Cross-period evidence has its own scope.
	UpperLogID                    int64
	ChangedUsers                  []int
	Previous, Digest              string
	Incomplete, ConflictingOwners bool
	Rows                          int64
	ByUser                        map[int]*BillingDayDifference
}

type BillingDayDifference struct {
	coverageLost                                                   bool
	ArkPending                                                     bool
	Digest                                                         string
	DeliveryGaps                                                   int64
	content                                                        hash.Hash
	Debits, Refunds, Gross, Returned, Requests                     int64
	MissingProjection, MissingSource, Changed, UnreadableReference int64
}

type billingComparisonSnapshotKey struct{}
type comparisonLimitKey struct{}
type comparisonMetricsKey struct{}

// Execution measurements stay out of immutable comparison evidence.
type BillingComparisonMetrics struct {
	Day           int64  `json:"day,omitempty"`
	Phase         string `json:"phase,omitempty"`
	DetailBatches int64  `json:"detail_batches"`
	DetailRows    int64  `json:"detail_rows"`
	DetailReadUS  int64  `json:"detail_read_us"`
	GuardBatches  int64  `json:"guard_batches"`
	GuardRows     int64  `json:"guard_rows"`
	ReusedGuards  int64  `json:"reused_guards"`
}

func WithBillingComparisonMetrics(ctx context.Context, metrics *BillingComparisonMetrics) context.Context {
	return context.WithValue(ctx, comparisonMetricsKey{}, metrics)
}

// A periodic idle calibration must not repeatedly interrupt the same large
// day. This marker only prevents learning a quiet baseline under load.
var activeComparisonSnapshots atomic.Int64

func BillingComparisonSnapshotActive() bool { return activeComparisonSnapshots.Load() > 0 }

// Cache lifetime is exactly one repeatable-read transaction. Never consult
// process caches or write dependency registrations during a comparison.
type billingComparisonSnapshot struct {
	usedRefundReferences bool
	expectedRows         int64
	sourceOnly           bool
	pool                 *gorm.DB
	refunds              map[[2]int]map[int64]int
	remaining            int
}

func (s *billingComparisonSnapshot) countRefunds(ctx context.Context, user, token int, ids []int64) (map[int64]int, error) {
	s.usedRefundReferences = true
	scope := [2]int{user, token}
	known := s.refunds[scope]
	for _, id := range ids {
		if _, ok := known[id]; ok {
			continue
		}
		counts, err := scanBillingStatementRefundReferences(ctx, user, token, ids, s.remaining)
		if err != nil {
			return nil, err
		}
		if len(counts) <= s.remaining {
			s.remaining -= len(counts) - len(known)
			s.refunds[scope] = counts
		}
		return counts, nil
	}
	return known, nil
}

type billingDayComparison struct {
	missingDeliveryDays  map[int64]bool
	missingDeliveryUsers map[int]bool
	target               *dailyReportStage
	restoring            bool
	recheck              *dailyReportStage
	BillingDayComparison
	digest       hash.Hash
	observed     int64
	matched      int64
	previousRows int64
}

func (c *billingDayComparison) scope(user int) *BillingDayDifference {
	if c.ByUser[user] == nil {
		c.ByUser[user] = &BillingDayDifference{content: sha256.New()}
	}
	return c.ByUser[user]
}

// CompareBillingReportDay runs only on the background pool. A transaction
// spanning both databases is required for links to refunds and task events.
func CompareBillingReportDay(ctx context.Context, start int64, explain BillingReportExplain) (*BillingDayComparison, error) {
	day := time.Unix(start, 0).In(UsageAnalyticsZone())
	if start <= 0 || start > time.Now().Unix() || day.Hour() != 0 || day.Minute() != 0 || day.Second() != 0 ||
		time.Now().Unix() < start+billingReportDaySeconds+dailyReportCloseDelay {
		return nil, errors.New("billing comparison requires a closed day")
	}
	c := &billingDayComparison{digest: sha256.New()}
	c.Start, c.ByUser = start, make(map[int]*BillingDayDifference)
	if err := admitReportComparison(ctx, start); err != nil {
		return nil, err
	}
	err := withBillingComparisonSnapshot(ctx, func(snapshot context.Context, tx *gorm.DB) error {
		end := start + billingReportDaySeconds
		upper, err := comparisonLogUpperID(snapshot, tx, start, end)
		if err != nil {
			return err
		}
		c.UpperLogID, c.SnapshotAt = upper, time.Now().UnixNano()
		snapshot = context.WithValue(snapshot, dailyReportLogBoundaryKey{}, upper)
		if err := c.checkReportDependencies(snapshot, tx); err != nil {
			return err
		}
		return projectBillingReportDay(snapshot, start, "", "", nil, explain, c)
	})
	if err != nil {
		return nil, err
	}
	return &c.BillingDayComparison, nil
}

func (c *billingDayComparison) checkReportDependencies(snapshot context.Context, tx *gorm.DB) error {
	start, end := c.Start, c.Start+billingReportDaySeconds
	for _, query := range []*gorm.DB{pendingArkInferenceOrMeter(tx, start, end), pendingArkStorageDelivery(tx, start, end)} {
		var users []int
		if err := executeDailyReportBatch(snapshot, func(ctx context.Context) error {
			ctx, cancel := context.WithTimeout(ctx, dailyReportBatchTimeout(ctx))
			defer cancel()
			return query.WithContext(ctx).Distinct().Pluck("ark_prefix_caches.user_id", &users).Error
		}); err != nil {
			return err
		}
		for _, user := range users {
			if user <= 0 {
				c.Incomplete = true
			}
			c.scope(user).ArkPending = true
		}
	}
	if err := c.checkDeliveries(snapshot, tx, end); err != nil {
		return err
	}
	return nil
}

// Only the primary log scan is period-bounded. Duplicate refund references
// and delivery evidence still use the entire repeatable-read snapshot.
func comparisonLogUpperID(ctx context.Context, tx *gorm.DB, start, endExclusive int64) (int64, error) {
	var upper int64
	err := executeObservedDailyReportBatch(ctx, 5*time.Second, func(batch context.Context) error {
		var err error
		upper, err = logWindowUpperID(tx.WithContext(batch), start, endExclusive-1)
		return err
	})
	return upper, err
}

// Every comparison owns a new snapshot and its own refund reference cache.
// Time is an audit label. Visibility is defined by the database transaction.
func withBillingComparisonSnapshot(ctx context.Context, read func(context.Context, *gorm.DB) error) error {
	db := usageReportMainDB(ctx)
	if db == nil || db != usageReportLogDB(ctx) || !DailyReportSourceSupported() {
		return errors.New("billing comparison requires a shared SQL snapshot")
	}
	if err := usageReportBeforeBatch(ctx); err != nil {
		return err
	}
	activeComparisonSnapshots.Add(1)
	defer activeComparisonSnapshots.Add(-1)
	ctx, cancel := context.WithTimeout(ctx, comparisonSnapshotLimit)
	defer cancel()
	ctx = context.WithValue(ctx, dailyReportNoParkKey{}, true)
	opts := &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
	if db.Dialector.Name() == "sqlite" {
		opts = &sql.TxOptions{Isolation: sql.LevelSerializable}
	}
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		snapshot := context.WithValue(ctx, usageReportSourceKey{}, usageReportSource{main: tx, logs: tx})
		snapshot = context.WithValue(snapshot, billingComparisonSnapshotKey{}, &billingComparisonSnapshot{pool: db, refunds: make(map[[2]int]map[int64]int), remaining: 20000})
		if db.Dialector.Name() == "sqlite" {
			snapshot = context.WithValue(snapshot, dailyReportProbeTransactionKey{}, tx)
		}
		return read(snapshot, tx)
	}, opts)
}

func (c *billingDayComparison) baseline(ctx context.Context, db *gorm.DB, head billingReportHead, candidate billingReportGeneration) error {
	c.Previous = head.Generation
	if !c.restoring {
		c.Incomplete = c.Incomplete || candidate.Incomplete
	}
	if head.Generation == "" {
		// No detail pages. The source cursor already paces each page.
		if snapshot, _ := ctx.Value(billingComparisonSnapshotKey{}).(*billingComparisonSnapshot); snapshot != nil {
			snapshot.sourceOnly = true
		}
		return nil
	}
	var previous billingReportGeneration
	if err := db.Where("id = ? AND start = ? AND published = ?", head.Generation, c.Start, true).Take(&previous).Error; err != nil {
		return err
	}
	if snapshot, _ := ctx.Value(billingComparisonSnapshotKey{}).(*billingComparisonSnapshot); snapshot != nil {
		snapshot.expectedRows = previous.Rows
		snapshot.sourceOnly = previous.Rows == 0
	}
	if !c.restoring {
		c.Incomplete = c.Incomplete || previous.Incomplete || previous.HistoricalSource == dailyReportSourceMissing
	}
	c.previousRows = previous.Rows
	return nil
}

// Each matched detail already identifies its owner. In the common case
// every old key matched an identical line, so only count the keys. Fetch
// owners for attribution if any old row is missing or changed.
func (c *billingDayComparison) checkPrevious(ctx context.Context, db *gorm.DB) error {
	if c.Previous == "" {
		return nil
	}
	keysOnly := db.Dialector.Name() == "postgres" && c.matched == c.previousRows && !c.ConflictingOwners
	for _, scope := range c.ByUser {
		if scope.Changed != 0 {
			keysOnly = false
		}
	}
	// A whole-generation GROUP BY can outlive the short batch deadline.
	// The monthly primary key covers source_id and the month predicate.
	// Read to exhaustion even when the recorded row count is wrong.
	const keyBatch = 2048
	keys := make([]struct {
		UserID   int
		SourceID int64
	}, 0, keyBatch)
	var total, after int64
	for {
		if err := usageReportBeforeBatch(ctx); err != nil {
			return err
		}
		keys = keys[:0]
		if err := executeDailyReportBatch(ctx, func(batch context.Context) error {
			read, cancel := context.WithTimeout(batch, dailyReportBatchTimeout(batch))
			defer cancel()
			q := billingLinesForDay(db.WithContext(read), c.Start).Model(&billingReportLine{}).Where("generation = ?", c.Previous)
			if keysOnly {
				q = q.Select("source_id")
			} else {
				q = q.Select("user_id, source_id")
			}
			if total > 0 {
				q = q.Where("source_id > ?", after)
			}
			return q.Order("source_id").Limit(keyBatch).Find(&keys).Error
		}); err != nil {
			return err
		}
		if !keysOnly {
			for _, key := range keys {
				c.scope(key.UserID).MissingSource++
			}
		}
		total += int64(len(keys))
		if len(keys) < keyBatch {
			if keysOnly && total != c.matched {
				// The declared total was wrong. Attribute every old row.
				keysOnly = false
				total, after = 0, 0
				continue
			}
			break
		}
		after = keys[len(keys)-1].SourceID
	}
	if keysOnly {
		for _, scope := range c.ByUser {
			scope.MissingSource = 0
		}
	}
	if total != c.previousRows {
		c.Incomplete = true
	}
	return nil
}

func (c *billingDayComparison) compare(ctx context.Context, db *gorm.DB, rows []billingReportLine) error {
	if err := usageReportBeforeBatch(ctx); err != nil {
		return err
	}
	// Keep the canonical digest in source order. Read the previous
	// version as a cursor: even narrow candidates can replace wide rows.
	pending := make(map[int64]int, len(rows))
	ids := make([]int64, 0, len(rows))
	for index, line := range rows {
		if _, duplicate := pending[line.SourceID]; duplicate {
			return errors.New("duplicate billing source")
		}
		pending[line.SourceID] = index
		ids = append(ids, line.SourceID)
		c.observed++
		scope := c.scope(line.UserID)
		scope.MissingProjection++
		// Scheduled reuse needs exact line equality but never publishes a
		// comparison digest. Avoid serializing and hashing every wide row twice.
		if c.recheck != nil {
			continue
		}
		// Generation identity and change annotations are not settlement facts.
		line.Generation = ""
		raw, err := common.Marshal(line)
		if err != nil {
			return err
		}
		c.digest.Write(raw)
		scope.content.Write(raw)
		if line.FundGroup != "" {
			scope.Requests += line.BillableRequests
			if line.LogType == LogTypeRefund {
				scope.Refunds++
				scope.Returned -= line.CustomerCharge
			} else {
				scope.Debits++
				scope.Gross += line.CustomerCharge
			}
		}
	}
	if c.Previous == "" {
		return nil
	}
	return executeDailyReportBatch(ctx, func(batch context.Context) error {
		read, cancel := context.WithTimeout(batch, dailyReportBatchTimeout(batch))
		defer cancel()
		started := time.Now()
		query := billingLinesForDay(db.WithContext(read), c.Start).Model(&billingReportLine{}).Where("generation = ? AND source_id IN ?", c.Previous, ids)
		cursor, err := query.Rows()
		if err != nil {
			return err
		}
		defer cursor.Close()
		for cursor.Next() {
			var old billingReportLine
			if err := query.ScanRows(cursor, &old); err != nil {
				return err
			}
			index, ok := pending[old.SourceID]
			if !ok {
				return ErrBillingStatementSourceIncomplete
			}
			delete(pending, old.SourceID)
			line := rows[index]
			line.Generation = ""
			scope := c.scope(line.UserID)
			scope.MissingProjection--
			owner := c.scope(old.UserID)
			owner.MissingSource--
			c.matched++
			if old.UserID != line.UserID {
				c.ConflictingOwners = true
				owner.Changed++
			}
			old.Generation, old.PreviousOriginal, old.PreviousOriginalMissing = "", "", false
			if old.RootTaskRef != "" {
				var detail UpstreamBillingDetailItem
				if err := old.setUpstreamTaskID(&detail); err != nil {
					owner.UnreadableReference++
				}
				old.RootTaskRef = detail.UpstreamTaskId
			}
			if old != line {
				if err := checkOriginalLineCoverage(old, &line, false); err != nil {
					scope.coverageLost = true
				}
				scope.Changed++
			}
		}
		if err := cursor.Err(); err != nil {
			return err
		}
		if metrics, _ := ctx.Value(comparisonMetricsKey{}).(*BillingComparisonMetrics); metrics != nil {
			metrics.DetailBatches++
			metrics.DetailRows += int64(len(rows) - len(pending))
			metrics.DetailReadUS += time.Since(started).Microseconds()
		}
		return nil
	})
}

func (c *billingDayComparison) finish(ctx context.Context, rows int64) error {
	if rows != c.observed {
		return errors.New("incomplete billing comparison")
	}
	if err := c.checkPrevious(ctx, usageReportMainDB(ctx)); err != nil {
		return err
	}
	for _, scope := range c.ByUser {
		scope.Digest = hex.EncodeToString(scope.content.Sum(nil))
		scope.content = nil
		if scope.MissingSource < 0 {
			return errors.New("duplicate source in billing comparison")
		}
	}
	c.Digest = hex.EncodeToString(c.digest.Sum(nil))
	c.Rows = rows
	return usageReportBeforeBatch(ctx)
}
