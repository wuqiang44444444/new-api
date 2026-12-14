package model

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"hash"
	"math"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// This report is evidence for review, never an instruction to debit or repair.
// Only customer-safe identifiers and facts leave this boundary.
type BillingSourceRelatedLog struct {
	ID              int   `json:"id"`
	CreatedAt       int64 `json:"created_at"`
	LogType         int   `json:"log_type"`
	Quota           int64 `json:"quota,string"`
	IdentityMatches bool  `json:"identity_matches"`
}
type BillingSourceIssue struct {
	CanCloseDifference bool `json:"can_close_difference,omitempty"`
	differenceEvidence string
	DecisionID         int64                     `json:"decision_id"`
	ID                 string                    `json:"id"`
	Kind               string                    `json:"kind"`
	Blocking           bool                      `json:"blocking"`
	LogID              int                       `json:"log_id"`
	TaskRowID          int64                     `json:"task_row_id"`
	CreatedAt          int64                     `json:"created_at"`
	Model              string                    `json:"model"`
	LogType            int                       `json:"log_type"`
	Quota              int64                     `json:"quota,string"`
	TargetQuota        *int64                    `json:"target_quota,string,omitempty"`
	RelatedLogIDs      []int                     `json:"related_log_ids"`
	Reasons            []string                  `json:"reasons"`
	Reviewed           bool                      `json:"reviewed"`
	Note               string                    `json:"note"`
	ActorID            int                       `json:"actor_id"`
	ReviewedAt         int64                     `json:"reviewed_at"`
	RelatedLogs        []BillingSourceRelatedLog `json:"related_logs"`
}
type billingSourceStamp struct {
	Generation int64 `json:"generation"`
	Parser     int   `json:"parser"`
}
type BillingSourceAuditIssue struct {
	ID        int64 `json:"id"`
	ActorID   int   `json:"actor_id"`
	CreatedAt int64 `json:"created_at"`
}
type BillingSourceReview struct {
	PendingRequests      []BillingSourceDecisionRecord   `json:"pending_requests"`
	AuditIssues          []BillingSourceAuditIssue       `json:"audit_issues"`
	DecisionVersion      int                             `json:"decision_version"`
	History              []BillingSourceDecisionRecord   `json:"history"`
	UserID               int                             `json:"user_id"`
	Start                int64                           `json:"start"`
	End                  int64                           `json:"end"`
	CapturedAt           int64                           `json:"captured_at"`
	Fingerprint          string                          `json:"fingerprint"`
	Rows                 int64                           `json:"rows"`
	NetQuota             int64                           `json:"net_quota,string"`
	Blockers             int                             `json:"blockers"`
	Pending              int                             `json:"pending"`
	Issues               []BillingSourceIssue            `json:"issues"`
	Retention            BillingStatementRetentionStatus `json:"retention_status"`
	RetentionReason      string                          `json:"retention_reason,omitempty"`
	RetentionUpdatedAt   int64                           `json:"retention_updated_at,omitempty"`
	RetentionNeedsReview bool                            `json:"retention_needs_review,omitempty"`
	stamp                billingSourceStamp

	historyBudget int
}

func billingSourceReviewStamp(ctx context.Context, db *gorm.DB, user int) (billingSourceStamp, error) {
	s := billingSourceStamp{Parser: BillingStatementParserVersion}
	var m BillingStatementMaintenance
	if err := db.WithContext(ctx).First(&m, billingStatementMaintenanceRowID).Error; err != nil {
		return s, err
	}
	if m.Enabled {
		return s, ErrBillingStatementMaintenanceActive
	}
	s.Generation = m.Generation
	return s, nil
}

// Read the period first and expand to history for task/refund evidence. Page
// boundaries apply only to presentation. Cancellation never yields a report.
func GetBillingSourceReview(ctx context.Context, user int, start, end int64) (*BillingSourceReview, error) {
	return getBillingSourceReview(ctx, user, start, end, 64<<20)
}

func getBillingSourceReview(ctx context.Context, user int, start, end int64, byteBudget int) (*BillingSourceReview, error) {
	if BillingStatementsPaused() {
		return nil, ErrBillingStatementMaintenanceActive
	}
	if !BillingStatementVersionTopologyOK() {
		return nil, ErrBillingStatementVersionTopology
	}
	if user <= 0 || start != naturalMonthStartAt(start) || end != time.Unix(start, 0).In(time.FixedZone("Asia/Shanghai", 8*3600)).AddDate(0, 1, 0).Unix()-1 {
		return nil, ErrBillingStatementVersionConflict
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	var maintenance BillingStatementMaintenance
	if err := DB.WithContext(ctx).First(&maintenance, billingStatementMaintenanceRowID).Error; err != nil {
		return nil, err
	}
	if maintenance.Enabled {
		return nil, ErrBillingStatementMaintenanceActive
	}
	options := sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}
	if DB.Dialector.Name() == "sqlite" {
		options.Isolation = sql.LevelDefault
	}
	generation := maintenance.Generation
	var report *BillingSourceReview
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		report, err = scanBillingSourceReview(ctx, tx, user, start, end, byteBudget)
		return err
	}, &options)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	if err := DB.WithContext(ctx).First(&maintenance, billingStatementMaintenanceRowID).Error; err != nil {
		return nil, err
	}
	if maintenance.Enabled || maintenance.Generation != generation || maintenance.Generation != report.stamp.Generation {
		return nil, ErrBillingStatementMaintenanceActive
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return report, nil
}

func scanBillingSourceReview(ctx context.Context, tx *gorm.DB, user int, start, end int64, byteBudget int) (*BillingSourceReview, error) {
	budget := billingSourceReviewBudget{remaining: byteBudget}
	ctx = context.WithValue(ctx, usageReportSourceKey{}, usageReportSource{main: tx, logs: tx})
	// Snapshot queries must not consult a caller's export reference cache.
	ctx = context.WithValue(ctx, billingRefundReferenceCacheKey{}, nil)
	before, err := billingSourceReviewStamp(ctx, tx, user)
	if err != nil {
		return nil, err
	}
	out := &BillingSourceReview{DecisionVersion: BillingSourceDecisionVersion, UserID: user, Start: start, End: end, CapturedAt: nowSeconds(), Issues: []BillingSourceIssue{}, stamp: before, Retention: BillingStatementRetentionUnknown}
	var retention []BillingStatementRetention
	if err := tx.WithContext(ctx).Where("user_id = ? AND period_start = ?", user, start).Find(&retention).Error; err != nil {
		return nil, err
	}
	if len(retention) > 0 {
		out.Retention = retention[0].Status
		out.RetentionReason = retention[0].DisplayReason()
		if out.Retention == BillingStatementRetentionPartial {
			out.RetentionUpdatedAt = retention[0].UpdatedAt
		}
		if out.Retention == BillingStatementRetentionIntact || out.Retention == BillingStatementRetentionNone {
			err := verifyBillingSourceAttestation(ctx, tx, retention[0])
			if errors.Is(err, ErrBillingStatementSourceIncomplete) {
				out.RetentionNeedsReview = true
				out.Retention = BillingStatementRetentionUnknown
			} else if err != nil {
				return nil, err
			}
		}
	}
	source, closeSource, err := archiveReadDB(ctx, tx, "logs", start, end, user, nil)
	if err != nil {
		return nil, err
	}
	defer closeSource()
	history := false
	digest := sha256.New()
	write := func(v any, taskEvidence hash.Hash) error {
		b, e := common.Marshal(v)
		if e != nil {
			return e
		}
		_, _ = digest.Write(b)
		if taskEvidence != nil {
			_, _ = taskEvidence.Write(b)
		}
		return nil
	}
	if err := write([]any{user, start, end, before.Generation, before.Parser}, nil); err != nil {
		return nil, err
	}
	// Keep only task-linked rows for reconciliation, not all text logs.
	refs := map[[2]int]bool{}
	taskRefs := map[string]bool{}
	linked := map[string][]billingSourceRelatedEvidence{}
	preauth := map[int][]billingSourceRelatedEvidence{}
	for cursor := 0; ; {
		if err := usageReportBeforeBatch(ctx); err != nil {
			return nil, err
		}
		var logs []Log
		if err := executeDailyReportBatch(ctx, func(batch context.Context) error {
			read, cancel := context.WithTimeout(batch, 30*time.Second)
			defer cancel()
			query := source.WithContext(read).Model(&Log{}).Scopes(customerSettlementLogs).Where("user_id = ? AND type IN ?", user, []int{LogTypeConsume, LogTypeRefund})
			if history {
				query = query.Where("created_at IS NULL OR created_at < ? OR created_at > ?", start, end)
			} else {
				query = query.Where("created_at BETWEEN ? AND ?", start, end)
			}
			return query.Select([]string{"id", "user_id", "created_at", "token_id", "token_name", "channel_id", "model_name", "type", "quota", "prompt_tokens", "completion_tokens", "content", "other", "group", "request_id", "upstream_request_id"}).Where("id > ?", cursor).Order("id asc").Limit(500).Find(&logs).Error
		}); err != nil {
			return nil, err
		}
		if len(logs) == 0 {
			if history {
				break
			}
			// Even without a single log, a task created this month can be
			// settled. Its preauthorization or refund may be in another month.
			if len(taskRefs) == 0 && len(refs) == 0 {
				var task Task
				if err := executeDailyReportBatch(ctx, func(batch context.Context) error {
					return tx.WithContext(batch).Select("id").Where("user_id = ? AND created_at BETWEEN ? AND ?", user, start, end).Limit(1).Find(&task).Error
				}); err != nil {
					return nil, err
				}
				if task.ID == 0 {
					break
				}
			}
			closeSource()
			source, closeSource, err = archiveReadDB(ctx, tx, "logs", 0, 0, user, nil)
			if err != nil {
				return nil, err
			}
			defer closeSource()
			history, cursor = true, 0
			continue
		}
		// Bound retained evidence before parsing or building refund associations.
		// Only this batch's monthly refunds need classification; uniqueness still
		// uses the complete owner/key history in the existing evidence reader.
		batchBytes := 0
		var refunds []billingReconciliationLog
		var refundParsed []parsedBillingReconciliationLog
		for _, l := range logs {
			size := 1024 + len(l.Other) + len(l.Content) + len(l.ModelName) + len(l.TokenName) + len(l.Group)
			if err := budget.consume(size); err != nil {
				return nil, err
			}
			batchBytes += size
			if l.Type == LogTypeRefund && l.CreatedAt >= start && l.CreatedAt <= end {
				fact := billingReconciliationLog{UserId: l.UserId, TokenId: l.TokenId, ChannelId: l.ChannelId, ModelName: l.ModelName, Type: l.Type, Quota: l.Quota, PromptTokens: l.PromptTokens, CompletionTokens: l.CompletionTokens, Other: l.Other}
				refunds = append(refunds, fact)
				refundParsed = append(refundParsed, parseBillingReconciliationLog(fact))
			}
		}
		evidence, err := buildBillingStatementRefundEvidence(ctx, refunds, refundParsed)
		if err != nil {
			return nil, err
		}
		for _, l := range logs {
			if int64(l.Quota) > math.MaxInt32 {
				return nil, fmt.Errorf("invalid recorded quota")
			}
			var taskID string
			var preauthID int
			var relation struct {
				TaskID common.RawMessage `json:"task_id"`
				Admin  common.RawMessage `json:"admin_info"`
			}
			if common.UnmarshalJsonStr(l.Other, &relation) == nil {
				badTask := len(relation.TaskID) > 0 && common.Unmarshal(relation.TaskID, &taskID) != nil
				var admin map[string]common.RawMessage
				// Refunds also need malformed-reference detection. Escaped JSON
				// keys must always go through the decoder.
				inspect := l.Type == LogTypeRefund || bytes.Contains(relation.Admin, []byte("original_preauth_log_id")) || bytes.IndexByte(relation.Admin, '\\') >= 0
				badPreauth := inspect && len(relation.Admin) > 0 && common.Unmarshal(relation.Admin, &admin) != nil
				if raw := admin["original_preauth_log_id"]; len(raw) > 0 {
					badPreauth = common.Unmarshal(raw, &preauthID) != nil || preauthID < 0
				}
				manualRefund := l.Type == LogTypeRefund && preauthID > 0
				conflict := l.Type == LogTypeRefund && (badTask || badPreauth || manualRefund && taskID != "")
				if taskID != "" {
					key := fmt.Sprintf("%d:%s", l.TokenId, taskID)
					if err := budget.consume(1024 + len(l.Other) + len(l.ModelName) + len(key)); err != nil {
						return nil, err
					}
					linked[key] = append(linked[key], billingSourceRelatedEvidence{ID: l.Id, CreatedAt: l.CreatedAt, TokenID: l.TokenId, ChannelID: l.ChannelId, Model: billingSourceFrozenModel(l), Type: l.Type, Quota: l.Quota, Other: l.Other, ConflictingRefundReferences: conflict})
				}
				if manualRefund {
					if err := budget.consume(1024 + len(l.Other) + len(l.ModelName)); err != nil {
						return nil, err
					}
					preauth[preauthID] = append(preauth[preauthID], billingSourceRelatedEvidence{ID: l.Id, CreatedAt: l.CreatedAt, TokenID: l.TokenId, ChannelID: l.ChannelId, Model: billingSourceFrozenModel(l), Type: l.Type, Quota: l.Quota, Other: l.Other, ConflictingRefundReferences: conflict})
				}
			}
			if l.CreatedAt < start || l.CreatedAt > end {
				continue
			}
			if err := write(l, nil); err != nil {
				return nil, err
			}
			if preauthID > 0 {
				refs[[2]int{l.TokenId, preauthID}] = true
			}
			if taskID != "" {
				taskRefs[fmt.Sprintf("%d:%s", l.TokenId, taskID)] = true
			}
			if len(refs)+len(taskRefs) > billingSourceReviewMaxDependencies {
				return nil, ErrBillingSourceReviewBudget
			}
			out.Rows++
			if l.Type == LogTypeRefund {
				out.NetQuota -= int64(l.Quota)
			} else {
				out.NetQuota += int64(l.Quota)
			}
			fact := billingReconciliationLog{UserId: l.UserId, TokenId: l.TokenId, TokenName: l.TokenName, ChannelId: l.ChannelId, ModelName: l.ModelName, Type: l.Type, CreatedAt: l.CreatedAt, PromptTokens: l.PromptTokens, CompletionTokens: l.CompletionTokens, Quota: l.Quota, Other: l.Other, Content: l.Content, GroupName: l.Group}
			parsed := parseBillingReconciliationLog(fact)
			evidence.apply(fact, &parsed)
			reasons := []string{}
			if l.Quota < 0 {
				reasons = append(reasons, "invalid_quota")
			}
			if parsed.billingMode == BillingReconciliationModeUnknown {
				reasons = append(reasons, "unknown_billing_mode")
			}
			if parsed.inputTokensUnavailable {
				reasons = append(reasons, "input_usage_missing")
			}
			if parsed.cacheWriteUnavailable {
				reasons = append(reasons, "cache_usage_missing")
			}
			if parsed.unavailable {
				reasons = append(reasons, "metadata_unreadable")
			}
			if parsed.hasAuxiliaryCharge {
				reasons = append(reasons, "auxiliary_charge")
			}
			if len(reasons) > 0 || l.Quota < 0 {
				if err := budget.consume(1024 + len(parsed.customerModel)); err != nil {
					return nil, err
				}
				out.Issues = append(out.Issues, BillingSourceIssue{ID: fmt.Sprintf("log:%d", l.Id), Kind: "explanation", Blocking: l.Quota < 0, LogID: l.Id, CreatedAt: l.CreatedAt, Model: parsed.customerModel, LogType: l.Type, Quota: int64(l.Quota), Reasons: reasons, RelatedLogIDs: []int{l.Id}})
			}
		}
		cursor = logs[len(logs)-1].Id
		// Page-local evidence has been consumed; only explicit links and output
		// remain retained. History length must not become a billing cutoff.
		budget.remaining += batchBytes
	}
	// Preserve the previous ID order for fingerprints and decisions, even
	// for backfilled rows whose IDs do not follow their accounting dates.
	if history {
		byID := func(a, b billingSourceRelatedEvidence) int { return cmp.Compare(a.ID, b.ID) }
		for _, rows := range linked {
			slices.SortFunc(rows, byID)
		}
		for _, rows := range preauth {
			slices.SortFunc(rows, byID)
		}
	}
	// Bind external preauthorizations and all matching refunds, even when a
	// previously absent row appears later with a lower ID.
	ids := make([]int, 0, len(refs))
	for key := range refs {
		ids = append(ids, key[1])
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	for i := 0; i < len(ids); i += 256 {
		var originals []Log
		if err := source.Where("user_id=? AND id IN ?", user, ids[i:min(i+256, len(ids))]).Order("id,created_at").Find(&originals).Error; err != nil {
			return nil, err
		}
		for _, l := range originals {
			if refs[[2]int{l.TokenId, l.Id}] {
				if err := write(l, nil); err != nil {
					return nil, err
				}
			}
		}
		for _, id := range ids[i:min(i+256, len(ids))] {
			for _, l := range preauth[id] {
				if refs[[2]int{l.TokenID, id}] {
					if err := write(l, nil); err != nil {
						return nil, err
					}
				}
			}
		}
	}
	// A final task target and explicitly related log net are compared only as an
	// investigation signal. Missing identity or manual refunds are never repaired.
	for cursor := int64(0); history; {
		if err := usageReportBeforeBatch(ctx); err != nil {
			return nil, err
		}
		var tasks []Task
		if err := executeDailyReportBatch(ctx, func(batch context.Context) error {
			return tx.WithContext(batch).Select("id,created_at,task_id,user_id,app_id,channel_id,quota,properties,private_data,billing_state,status").Where("user_id = ? AND id > ?", user, cursor).Order("id asc").Limit(200).Find(&tasks).Error
		}); err != nil {
			return nil, err
		}
		if len(tasks) == 0 {
			break
		}
		// Count owners only for this page's exact app/task identities. A global
		// GROUP BY previously retained every task identity of the customer.
		identity := tx.Session(&gorm.Session{NewDB: true})
		for _, task := range tasks {
			identity = identity.Or("(app_id = ? AND task_id = ?)", task.AppID, task.TaskID)
		}
		var owners []struct {
			AppID  int
			TaskID string
			Count  int64
		}
		if err := tx.WithContext(ctx).Model(&Task{}).Select("app_id, task_id, COUNT(*) AS count").Where("user_id = ?", user).Where(identity).Group("app_id, task_id").Scan(&owners).Error; err != nil {
			return nil, err
		}
		counts := map[string]int64{}
		for _, owner := range owners {
			counts[fmt.Sprintf("%d:%s", owner.AppID, owner.TaskID)] = owner.Count
		}
		batchBytes := 0
		for _, task := range tasks {
			raw, err := common.Marshal(task.PrivateData)
			if err != nil {
				return nil, err
			}
			size := 1024 + len(raw) + len(task.TaskID) + len(task.Properties.OriginModelName)
			if err := budget.consume(size); err != nil {
				return nil, err
			}
			batchBytes += size
			if taskRefs[fmt.Sprintf("%d:%s", task.AppID, task.TaskID)] {
				if err := write([]any{task.ID, task.UserId, task.AppID, task.TaskID, task.ChannelId, task.Quota, task.PrivateData, task.Properties}, nil); err != nil {
					return nil, err
				}
			}
			a := task.PrivateData.AsyncBilling
			if a == nil || a.State != TaskBillingStateSettled || a.TargetQuota == nil {
				continue
			}
			key := fmt.Sprintf("%d:%s", task.PrivateData.TokenId, task.TaskID)
			rows := append([]billingSourceRelatedEvidence(nil), linked[key]...)
			// Match the formal statement's manual refund relationship. The
			// complete customer scan above includes references from other months.
			unverifiedRefunds := map[int]bool{}
			for _, original := range linked[key] {
				for _, refund := range preauth[original.ID] {
					rows = append(rows, refund)
					if len(preauth[original.ID]) != 1 ||
						!billingStatementManualRefundMatches(original.Type, user, original.TokenID, original.ChannelID, original.Model, original.Quota,
							billingStatementPreauthCandidate{key: billingStatementRefundKey{userID: user, tokenID: refund.TokenID, channelID: refund.ChannelID, model: refund.Model}, refQuota: int64(refund.Quota)}) {
						unverifiedRefunds[refund.ID] = true
					}
				}
			}
			relevant := task.CreatedAt >= start && task.CreatedAt <= end
			net := int64(0)
			ids := []int{}
			related := []BillingSourceRelatedLog{}
			seen := map[int]bool{}
			conflict := counts[fmt.Sprintf("%d:%s", task.AppID, task.TaskID)] != 1 || task.TaskID == ""
			for _, l := range rows {
				if seen[l.ID] {
					continue
				}
				seen[l.ID] = true
				if l.CreatedAt >= start && l.CreatedAt <= end {
					relevant = true
				}
				matches := l.TokenID == task.PrivateData.TokenId && l.ChannelID == task.ChannelId && l.Model == task.Properties.OriginModelName
				verified := matches && !l.ConflictingRefundReferences && !unverifiedRefunds[l.ID]
				related = append(related, BillingSourceRelatedLog{ID: l.ID, CreatedAt: l.CreatedAt, LogType: l.Type, Quota: int64(l.Quota), IdentityMatches: verified})
				if !verified || l.Quota < 0 {
					conflict = true
					continue
				}
				ids = append(ids, l.ID)
				if l.Type == LogTypeRefund {
					net -= int64(l.Quota)
				} else {
					net += int64(l.Quota)
				}
			}
			var taskEvidence hash.Hash
			if relevant {
				if net < int64(task.Quota) && len(ids) > 0 && !conflict && *a.TargetQuota == task.Quota {
					evidence, err := common.Marshal([]any{
						task.ID, task.UserId, task.AppID, task.TaskID, task.CreatedAt,
						task.ChannelId, task.PrivateData.TokenId, task.Properties.OriginModelName,
						task.Quota, a.State, *a.TargetQuota,
					})
					if err != nil {
						return nil, err
					}
					taskEvidence = sha256.New()
					_, _ = taskEvidence.Write(evidence)
				}
				if err := write([]any{task, task.PrivateData}, nil); err != nil {
					return nil, err
				}
				for _, l := range rows {
					if err := write([]any{l.ID, l.Type, l.Quota, l.CreatedAt, l.TokenID, l.ChannelID, l.Model, l.Other}, taskEvidence); err != nil {
						return nil, err
					}
				}

			}
			if !relevant || (net == int64(task.Quota) && !conflict && *a.TargetQuota == task.Quota) {
				continue
			}
			target := int64(task.Quota)
			reasons := []string{"task_log_net_mismatch"}
			if len(ids) == 0 {
				reasons = append(reasons, "no_explicit_task_logs")
			}
			if conflict {
				reasons = append(reasons, "identity_conflict")
			}
			if *a.TargetQuota != task.Quota {
				reasons = append(reasons, "settlement_target_conflict")
			}
			if err := budget.consume(1024 + len(task.Properties.OriginModelName) + 128*len(related)); err != nil {
				return nil, err
			}
			issue := BillingSourceIssue{ID: fmt.Sprintf("task:%d", task.ID), Kind: "task_amount", Blocking: true, TaskRowID: task.ID, CreatedAt: task.CreatedAt, Model: task.Properties.OriginModelName, Quota: net, TargetQuota: &target, RelatedLogIDs: ids, RelatedLogs: related, Reasons: reasons}
			if taskEvidence != nil {
				issue.differenceEvidence = fmt.Sprintf("%x", taskEvidence.Sum(nil))
			}
			out.Issues = append(out.Issues, issue)
		}
		cursor = tasks[len(tasks)-1].ID
		budget.remaining += batchBytes
	}
	if err := write(out.Issues, nil); err != nil {
		return nil, err
	}
	out.Fingerprint = fmt.Sprintf("%x", digest.Sum(nil))
	// The same allowance is reused for the replacement history read under lock;
	// it must not reset to a fresh full budget or charge the old history twice.
	out.historyBudget = budget.remaining
	if err := loadBillingSourceReviewNotes(ctx, tx, out); err != nil {
		return nil, err
	}

	if len(retention) > 0 && (out.Retention == BillingStatementRetentionIntact || out.Retention == BillingStatementRetentionNone) {
		var a billingSourceAttestation
		if common.UnmarshalJsonStr(string(retention[0].Detail), &a) != nil || a.Fingerprint != out.Fingerprint || out.Pending != 0 || out.Blockers != 0 {
			out.RetentionNeedsReview = true
			out.Retention = BillingStatementRetentionUnknown
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// Serialize only administrative changes. Source transactions never take this lock.
func lockBillingSourceReview(ctx context.Context, tx *gorm.DB, r *BillingSourceReview) error {
	m, err := lockBillingStatementMaintenanceTx(ctx, tx)
	if err != nil {
		return err
	}
	if m.Enabled || m.Generation != r.stamp.Generation || statementLogFailed(r.UserID, r.Start) {
		return ErrBillingStatementVersionConflict
	}
	return nil
}
