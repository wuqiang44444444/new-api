package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// A diagnostic for an existing pending draft. It must never authorize
// confirmation: independent evidence of continuous recording is still needed.
type billingDraftComparison struct {
	Maintenance        int64 `gorm:"primaryKey;autoIncrement:false"`
	VersionID          int64 `gorm:"primaryKey;autoIncrement:false"`
	CheckDay           int64 `gorm:"primaryKey;autoIncrement:false"`
	SnapshotAt         int64
	Manifest           string `gorm:"size:64"`
	Source             string `gorm:"size:64"`
	Artifacts          string `gorm:"size:64"`
	Decisions          string `gorm:"size:64"`
	MissingDays        int
	PendingDays        int
	ChangedLines       int64
	RefundConflicts    int64
	SourceRows         int64
	Gross              int64
	Returned           int64
	DeliveryGaps       int64
	ArkPending         bool
	DraftDigest        string `gorm:"size:64"`
	ActorUnavailable   bool
	DailyConflict      bool
	ProjectionConflict bool
	ArtifactConflict   bool
}

type BillingDraftExplainer func(*Log, *CustomerExportRow, float64)

// Read only the active draft. Confirmed versions and their downloads never
// participate in the comparison job's work queue.
func compareBillingDraft(ctx context.Context, generation, versionID int64, explain BillingDraftExplainer) (*billingDraftComparison, error) {
	check := billingDraftComparison{Maintenance: generation, VersionID: versionID}
	err := withBillingComparisonSnapshot(ctx, func(ctx context.Context, tx *gorm.DB) error {
		return compareBillingDraftSnapshot(ctx, tx, &check, explain, nil)
	})
	if err != nil {
		return nil, err
	}
	return &check, nil
}

func compareBillingDraftSnapshot(ctx context.Context, tx *gorm.DB, check *billingDraftComparison, explain BillingDraftExplainer, verified []BillingStatementArtifact) error {
	generation, versionID := check.Maintenance, check.VersionID
	current, err := billingObservationEpoch(tx)
	if err != nil {
		return err
	}
	if generation <= 0 || generation != current {
		return ErrBillingStatementMaintenanceActive
	}
	if check.SnapshotAt == 0 {
		check.SnapshotAt = time.Now().UnixNano()
	}
	now := time.Unix(0, check.SnapshotAt).In(UsageAnalyticsZone())
	check.CheckDay = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).Unix()
	var v BillingStatementVersion
	if err := tx.Where("id = ? AND status = ?", versionID, BillingStatementVersionPending).Take(&v).Error; err != nil {
		return err
	}
	if v.UserId <= 0 || v.PeriodStart != naturalMonthStartAt(v.PeriodStart) || v.PeriodEndExclusive != time.Unix(v.PeriodStart, 0).In(UsageAnalyticsZone()).AddDate(0, 1, 0).Unix() || v.PeriodEndExclusive > check.CheckDay {
		return ErrBillingStatementVersionConflict
	}
	var month BillingStatementMonth
	if err := tx.Where("id = ? AND user_id = ? AND period_start = ? AND active_draft_id = ?", v.MonthId, v.UserId, v.PeriodStart, v.ID).Take(&month).Error; err != nil {
		return err
	}
	var actor User
	if err := tx.WithContext(ctx).Select("id", "role", "status").Where("id = ?", v.CreatedBy).Limit(1).Find(&actor).Error; err != nil {
		return err
	}
	check.ActorUnavailable = v.CreatedBy <= 0 || actor.Role < common.RoleAdminUser || actor.Status != common.UserStatusEnabled
	raw, err := common.Marshal([]any{v.ID, v.DraftPublicId, v.UserId, v.CreatedBy, actor.Role, actor.Status, v.PeriodStart, v.PeriodEndExclusive, v.Timezone,
		v.CorrectsVersionId, month.CurrentVersionId, v.ParserVersion, v.DetailProjectionVersion, v.QuotaPerUnit, v.Currency, v.CurrencyRate, v.Language,
		v.SummaryProjection, v.ChannelProjection, v.Integrity})
	if err != nil {
		return err
	}
	check.DraftDigest = fmt.Sprintf("%x", sha256.Sum256(raw))
	check.ProjectionConflict = v.ParserVersion != BillingStatementParserVersion || v.Timezone != month.Timezone ||
		(month.CurrentVersionId == nil) != (v.CorrectsVersionId == nil) ||
		(month.CurrentVersionId != nil && v.CorrectsVersionId != nil && *month.CurrentVersionId != *v.CorrectsVersionId)
	upper, err := comparisonLogUpperID(ctx, tx, v.PeriodStart, v.PeriodEndExclusive)
	if err != nil {
		return err
	}
	ctx = context.WithValue(ctx, dailyReportLogBoundaryKey{}, upper)
	daily := make(map[int64]BillingStatementIntegrity, 31)
	if err := check.compareLines(ctx, tx, &v, explain, daily); err != nil {
		return err
	}
	if err := check.compareDays(ctx, tx, &v, daily); err != nil {
		return err
	}
	deliveries := billingDayComparison{}
	deliveries.Start, deliveries.ByUser = v.PeriodStart, make(map[int]*BillingDayDifference)
	if err := deliveries.checkDeliveries(ctx, tx, v.PeriodEndExclusive); err != nil {
		return err
	}
	if deliveries.Incomplete || deliveries.ConflictingOwners {
		check.ProjectionConflict = true
	}
	check.DeliveryGaps = deliveries.scope(v.UserId).DeliveryGaps
	if err := verifyArkCacheStatementSource(tx.WithContext(ctx), v.UserId, v.PeriodStart, v.PeriodEndExclusive); err != nil {
		if !errors.Is(err, ErrBillingStatementSourceIncomplete) {
			return err
		}
		check.ArkPending = true
	}
	var artifacts []BillingStatementArtifact
	if err := tx.Where("version_id = ?", v.ID).Order("id").Find(&artifacts).Error; err != nil {
		return err
	}
	if verified != nil && !slices.Equal(artifacts, verified) {
		return ErrBillingStatementVersionConflict
	}
	roles := map[string]bool{}
	artifactHash := sha256.New()
	for _, a := range artifacts {
		_, decodeErr := hex.DecodeString(a.Sha256)
		if decodeErr != nil || a.Staged || a.SizeBytes <= 0 || a.ObjectKey == "" || len(a.Sha256) != 64 || roles[a.Role] || a.Role == "detail_csv" && a.LineCount != check.SourceRows {
			check.ArtifactConflict = true
		}
		roles[a.Role] = true
		raw, err := common.Marshal([]any{a.ID, a.Role, a.Language, a.FormatVersion, a.StoreIdentity, a.ObjectKey, a.Sha256, a.SizeBytes, a.LineCount, a.Staged})
		if err != nil {
			return err
		}
		artifactHash.Write(raw)
	}
	check.ArtifactConflict = check.ArtifactConflict || !roles["summary_csv"] || !roles["detail_csv"]
	check.Artifacts = fmt.Sprintf("%x", artifactHash.Sum(nil))
	history := sha256.New()
	for cursor := int64(0); ; {
		if err := usageReportBeforeBatch(ctx); err != nil {
			return err
		}
		var notes []BillingStatementAudit
		if err := tx.WithContext(ctx).Select("id", "reason", "actor_id", "created_at", "result").
			Where("action = ? AND idempotency_key = ? AND id > ?", "review_source_issue", billingSourceReviewKey(v.UserId, v.PeriodStart), cursor).
			Order("id").Limit(100).Find(&notes).Error; err != nil {
			return err
		}
		for _, note := range notes {
			raw, err := common.Marshal([]any{note.ID, note.ActorId, note.CreatedAt, note.Reason, note.Result})
			if err != nil {
				return err
			}
			history.Write(raw)
			cursor = note.ID
		}
		if len(notes) < 100 {
			break
		}
	}
	check.Decisions = fmt.Sprintf("%x", history.Sum(nil))
	return ctx.Err()
}

func (o billingReportObservation) verifiedReport() (*BillingDayComparison, error) {
	var report BillingDayComparison
	if o.EvidenceHash != fmt.Sprintf("%x", sha256.Sum256([]byte(o.Evidence))) ||
		common.UnmarshalJsonStr(string(o.Evidence), &report) != nil || report.Start != o.Start || report.SnapshotAt != o.SnapshotAt ||
		report.Digest != o.Digest || report.Previous != o.Previous || report.Rows != o.Rows || report.ByUser == nil {
		return nil, ErrBillingStatementSourceIncomplete
	}
	return &report, nil
}

func (c *billingDraftComparison) compareDays(ctx context.Context, tx *gorm.DB, v *BillingStatementVersion, daily map[int64]BillingStatementIntegrity) error {
	h := sha256.New()
	var totals BillingStatementIntegrity
	for day := v.PeriodStart; day < v.PeriodEndExclusive; day += billingReportDaySeconds {
		if err := usageReportBeforeBatch(ctx); err != nil {
			return err
		}
		var latest billingReportObservation
		err := executeDailyReportBatch(ctx, func(ctx context.Context) error {
			return tx.WithContext(ctx).Where("maintenance = ? AND start = ?", c.Maintenance, day).Order("attempt DESC").Limit(1).Find(&latest).Error
		})
		if err != nil {
			return err
		}
		if latest.Attempt == 0 {
			c.MissingDays++
			continue
		}
		if latest.Attempt > 1 {
			var initial billingReportObservation
			if err := tx.WithContext(ctx).Where("maintenance = ? AND start = ? AND attempt = 1", c.Maintenance, day).Limit(1).Find(&initial).Error; err != nil {
				return err
			}
			if _, err := initial.verifiedReport(); err != nil {
				return err
			}
			if initial.Phase != "initial" || initial.SnapshotAt >= latest.SnapshotAt || initial.SnapshotAt < time.Unix(day+billingReportDaySeconds+dailyReportCloseDelay, 0).UnixNano() {
				return ErrBillingStatementSourceIncomplete
			}
		}
		result, err := latest.verifiedReport()
		if err != nil {
			return err
		}
		var head billingReportHead
		if err := tx.WithContext(ctx).Table("billing_report_heads AS h").Select("h.start,h.generation").
			Joins("JOIN billing_report_generations AS g ON g.id = h.generation AND g.start = h.start").
			Where("h.start = ? AND g.published = ? AND g.incomplete = ?", day, true, false).Limit(1).Scan(&head).Error; err != nil {
			return err
		}
		user := result.ByUser[v.UserId]
		blocked := result.Incomplete || result.ConflictingOwners || result.Rows <= 0 || latest.SnapshotAt > c.SnapshotAt || latest.Attempt < 2 ||
			(latest.Phase != "review" && latest.Phase != "retry") || latest.Previous == "" || head.Generation != latest.Previous ||
			latest.ReplayVersion != CustomerOriginalReplayVersion || latest.DetailVersion != CustomerBillingDetailProjectionVersion ||
			latest.SnapshotAt < time.Unix(day+2*billingReportDaySeconds+dailyReportCloseDelay, 0).UnixNano() || slices.Contains(result.ChangedUsers, v.UserId)
		actual := daily[day]
		if user == nil && actual.Rows > 0 {
			c.DailyConflict = true
		}
		if user != nil {
			if user.Gross < 0 || user.Returned < 0 || user.Debits < 0 || user.Refunds < 0 || user.Gross > math.MaxInt64-totals.Gross || user.Returned > math.MaxInt64-totals.Refund || user.Debits > math.MaxInt64-totals.Rows-user.Refunds {
				return ErrBillingStatementSourceIncomplete
			}
			if actual.Gross != user.Gross || actual.Refund != user.Returned || actual.Rows != user.Debits+user.Refunds {
				c.DailyConflict = true
			}
			totals.Gross += user.Gross
			totals.Refund += user.Returned
			totals.Rows += user.Debits + user.Refunds
			blocked = blocked || user.disputed()
		}
		if blocked {
			c.PendingDays++
		}
		raw, err := common.Marshal([]any{v.UserId, day, latest.Previous, latest.Attempt, latest.SnapshotAt, latest.Phase, latest.ReplayVersion, latest.DetailVersion, blocked, user})
		if err != nil {
			return err
		}
		h.Write(raw)
	}
	c.DailyConflict = c.DailyConflict || totals.Gross != c.Gross || totals.Refund != c.Returned || totals.Rows != c.SourceRows
	c.Manifest = fmt.Sprintf("%x", h.Sum(nil))
	return nil
}

// Compare the same customer-safe facts and ordering used by generation. The
// snapshot includes refunds outside the month referencing the same original.
func (c *billingDraftComparison) compareLines(ctx context.Context, tx *gorm.DB, v *BillingStatementVersion, explain BillingDraftExplainer, daily map[int64]BillingStatementIntegrity) error {
	h := sha256.New()
	var lines []BillingStatementVersionLine
	var stored int64
	if err := executeDailyReportBatch(ctx, func(ctx context.Context) error {
		return tx.WithContext(ctx).Model(&BillingStatementVersionLine{}).Where("version_id = ?", v.ID).Count(&stored).Error
	}); err != nil {
		return err
	}
	policy := BillingStatementReadPolicy{BeforeBatch: usageReportBeforeBatch, BatchTimeout: dailyReportBatchTimeout(ctx)}
	if explain != nil {
		policy.ExplainUnitPrices = func(log *Log, row *CustomerExportRow) { explain(log, row, v.QuotaPerUnit) }
	}
	policy.ObserveFact = func(line BillingStatementVersionLine, _ *Log) error {
		if len(lines) == 0 && c.SourceRows < stored {
			if err := executeDailyReportBatch(ctx, func(ctx context.Context) error {
				return tx.WithContext(ctx).Where("version_id = ? AND sequence >= ?", v.ID, c.SourceRows).Order("sequence").Limit(500).Find(&lines).Error
			}); err != nil {
				return err
			}
		}
		line.Sequence, line.VersionId = c.SourceRows, v.ID
		if len(lines) > 0 {
			line.ID = lines[0].ID
			if line != lines[0] {
				c.ChangedLines++
			}
			lines = lines[1:]
		} else {
			c.ChangedLines++
		}
		if line.Quota < 0 || line.Quota > math.MaxInt32 || (line.LogType == LogTypeRefund && line.Quota > math.MaxInt64-c.Returned) || (line.LogType == LogTypeConsume && line.Quota > math.MaxInt64-c.Gross) {
			return ErrBillingStatementSourceIncomplete
		}
		day := line.CreatedAt - (line.CreatedAt-v.PeriodStart)%billingReportDaySeconds
		total := daily[day]
		total.Rows++
		c.SourceRows++
		if line.LogType == LogTypeRefund {
			c.Returned += line.Quota
			total.Refund += line.Quota
		} else {
			c.Gross += line.Quota
			total.Gross += line.Quota
		}
		daily[day] = total
		raw, err := common.Marshal([]any{line, line.FundGroup, line.Facts})
		if err != nil {
			return err
		}
		h.Write(raw)
		return nil
	}
	source, closeSource, err := archiveReadDB(ctx, tx, "logs", v.PeriodStart, v.PeriodEndExclusive-1, v.UserId, nil)
	if err != nil {
		return err
	}
	defer closeSource()
	query := source.Model(&Log{}).Scopes(customerSettlementLogs).Where("user_id = ? AND type IN ? AND created_at >= ? AND created_at < ?", v.UserId, []int{LogTypeConsume, LogTypeRefund}, v.PeriodStart, v.PeriodEndExclusive)
	err = scanBillingStatementFacts(ctx, query, policy, func(fact billingReconciliationLog, parsed parsedBillingReconciliationLog) error {
		if fact.Type == LogTypeRefund && parsed.refundPreauthLogId > 0 {
			id := int64(parsed.refundPreauthLogId)
			counts, err := countBillingStatementRefundReferences(ctx, v.UserId, fact.TokenId, []int64{id})
			if err != nil {
				return err
			}
			if counts[id] != 1 {
				c.RefundConflicts++
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	c.ChangedLines += max(0, stored-c.SourceRows)
	c.Source = fmt.Sprintf("%x", h.Sum(nil))
	for _, dimension := range []string{"api_key", "channel"} {
		view, err := ReadBillingStatementProjection(v, dimension, nil, "", "")
		if err != nil || view.UserId != v.UserId || view.Dimension != dimension || view.Summary.GrossQuota != c.Gross || view.Summary.RefundQuota != c.Returned || view.Summary.NetQuota != c.Gross-c.Returned {
			c.ProjectionConflict = true
		}
	}
	var integrity BillingStatementIntegrity
	if common.UnmarshalJsonStr(v.Integrity, &integrity) != nil || integrity.Rows != c.SourceRows || integrity.Gross != c.Gross || integrity.Refund != c.Returned {
		c.ProjectionConflict = true
	}
	return nil
}

// Once daily work has yielded, compare at most one prior pending draft per pass.
// The observation is append-only. It cannot mutate the active or confirmed version.
func compareNextPausedDraft(ctx context.Context, db *gorm.DB, taskID, runnerID string, generation int64, now time.Time, explain BillingDraftExplainer) (BillingComparisonOutcome, error) {
	local := now.In(UsageAnalyticsZone())
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, local.Location()).Unix()
	var candidate struct{ ID int64 }
	if err := usageReportBeforeBatch(ctx); err != nil {
		return "", err
	}
	probe, stop := context.WithTimeout(ctx, dailyReportBatchTimeout(ctx))
	err := db.WithContext(probe).Table("billing_statement_versions AS v").Select("v.id").
		Joins("JOIN billing_statement_months AS m ON m.id = v.month_id AND m.user_id = v.user_id AND m.active_draft_id = v.id").
		Where("v.status = ? AND v.period_end_exclusive <= ?", BillingStatementVersionPending, today).
		Where("NOT EXISTS (SELECT 1 FROM billing_draft_comparisons c WHERE c.maintenance = ? AND c.version_id = v.id AND c.check_day = ?)", generation, today).
		Order("v.id").Limit(1).Find(&candidate).Error
	stop()
	if err != nil {
		return "", err
	}
	if candidate.ID == 0 {
		return ComparisonIdle, nil
	}
	result, err := compareBillingDraft(ctx, generation, candidate.ID, explain)
	if err != nil {
		return "", err
	}
	err = saveBillingComparison(ctx, db, taskID, runnerID, generation, func(tx *gorm.DB) error {
		var v BillingStatementVersion
		if err := lockForUpdate(tx).Select("id", "month_id").Where("id = ? AND status = ?", candidate.ID, BillingStatementVersionPending).Take(&v).Error; err != nil {
			return err
		}
		var month BillingStatementMonth
		if err := lockForUpdate(tx).Select("id").Where("id = ? AND active_draft_id = ?", v.MonthId, v.ID).Take(&month).Error; err != nil {
			return err
		}
		return tx.Create(result).Error
	})
	if err != nil {
		return "", err
	}
	return ComparisonDraft, nil
}
