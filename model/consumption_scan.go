package model

import (
	"context"
	"maps"
	"slices"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
)

func (p *consumptionPage) record(head consumptionDay, owner int, id int64, ref string, f *consumptionFact, err error) {
	if err != nil {
		p.Exceptions = append(p.Exceptions, consumptionException{Day: head.Day, UserID: max(0, owner), Level: "range", Source: head.Source, SourceID: id, Digest: consumptionDigest(ref), Reason: "evidence"})
	} else if f != nil {
		p.Rows = append(p.Rows, *f)
	}
}

func readConsumptionPage(ctx context.Context, h consumptionDay, limit int) (consumptionPage, error) {
	var p consumptionPage
	db := usageReportMainDB(ctx).WithContext(ctx)
	start, end := h.Day, h.Day+billingReportDaySeconds
	switch h.Source {
	case consumptionLogs:
		logs, err := readConsumptionLogPage(ctx, usageReportLogDB(ctx), start, end, logPageCursor{Time: h.Cursor.At, ID: int(h.Cursor.RowID)}, limit)
		if err != nil {
			return p, err
		}
		p.Done = len(logs) < limit
		if len(logs) == 0 {
			return p, nil
		}
		last := logs[len(logs)-1]
		p.Next = consumptionCursor{At: last.CreatedAt, RowID: int64(last.Id)}
		if err = readConsumptionLogs(ctx, h, logs, &p); err != nil {
			return p, err
		}
		return p, nil
	case consumptionTasks:
		var rows []consumptionTaskRow
		q := db.Model(&Task{}).Select(consumptionTaskColumns).Where("finish_time >= ? AND finish_time < ? AND id > ?", start, end, h.Cursor.RowID).Order("id").Limit(limit)
		if h.PublishedAt != 0 {
			q = q.Select("id")
		}
		if err := q.Find(&rows).Error; err != nil {
			return p, err
		}
		p.Done = len(rows) < limit
		if len(rows) > 0 {
			p.Next.RowID = rows[len(rows)-1].ID
		}
		if h.PublishedAt != 0 {
			if err := loadNewConsumption(db.Model(&Task{}).Select(consumptionTaskColumns), &rows, func(t consumptionTaskRow) (int64, []any) { return t.ID, []any{"task", t.ID} }); err != nil {
				return p, err
			}
		}
		if err := readConsumptionTasks(ctx, h, rows, &p); err != nil {
			return p, err
		}

	case consumptionBatches:
		return readConsumptionBatch(db, h, limit)
	case consumptionSessions:
		var caches []consumptionSessionRow
		q := db.Model(&ArkPrefixCache{}).Select(consumptionSessionColumns).Where("inference_settled_at >= ? AND inference_settled_at < ? AND id > ?", start, end, h.Cursor.Reference).Order("id").Limit(limit)
		if h.PublishedAt != 0 {
			q = q.Select("id")
		}
		if err := q.Find(&caches).Error; err != nil {
			return p, err
		}
		p.Done = len(caches) < limit
		if len(caches) > 0 {
			p.Next.Reference = caches[len(caches)-1].ID
		}
		if h.PublishedAt != 0 {
			if err := loadNewConsumption(db.Model(&ArkPrefixCache{}).Select(consumptionSessionColumns), &caches, func(c consumptionSessionRow) (string, []any) { return c.ID, []any{"session", c.ID} }); err != nil {
				return p, err
			}
		}
		delivered, err := consumptionSessionLogs(ctx, caches)
		if err != nil {
			return p, err
		}
		for _, cache := range caches {
			f, err := consumptionFromArk(cache.ArkPrefixCache, nil, delivered[cache.ID], cache.QuotaMissing)
			p.record(h, cache.UserID, 0, cache.ID, f, err)
		}
	case consumptionHours:
		var hours []ArkPrefixCacheHour
		if err := db.Select("id,cache_id,hour_start").Where("hour_start >= ? AND hour_start < ? AND id > ?", start, end, h.Cursor.RowID).Order("id").Limit(limit).Find(&hours).Error; err != nil {
			return p, err
		}
		p.Done = len(hours) < limit
		if len(hours) > 0 {
			p.Next.RowID = hours[len(hours)-1].ID
		}
		var ids []int64
		if h.PublishedAt != 0 {
			var err error
			ids, err = newConsumptionIDs(db, hours, func(hr ArkPrefixCacheHour) (int64, []any) { return hr.ID, []any{"storage", hr.CacheID, hr.HourStart} })
			if err != nil {
				return p, err
			}
		} else {
			for _, hour := range hours {
				ids = append(ids, hour.ID)
			}
		}
		if err := readConsumptionHours(db, h, ids, &p); err != nil {
			return p, err
		}

	default:
		return p, errConsumptionEvidence
	}
	return p, nil
}

// The cursor is captured before filtering. Fetch full records for unseen keys only.
func loadNewConsumption[T any, K int64 | string](db *gorm.DB, rows *[]T, key func(T) (K, []any)) error {
	ids, err := newConsumptionIDs(db.Session(&gorm.Session{NewDB: true}), *rows, key)
	if err != nil {
		return err
	}
	*rows = nil
	if len(ids) == 0 {
		return nil
	}
	return db.Where("id IN ?", ids).Order("id").Find(rows).Error
}

func newConsumptionIDs[T any, K int64 | string](db *gorm.DB, rows []T, key func(T) (K, []any)) ([]K, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	wanted := map[string]K{}
	for _, row := range rows {
		id, k := key(row)
		raw, err := common.Marshal(k)
		if err != nil {
			return nil, err
		}
		hash := consumptionDigest(string(raw))
		if _, ok := wanted[hash]; !ok {
			wanted[hash] = id
		}
	}
	var known []string
	if err := db.Model(&consumptionIdentity{}).Where("digest IN ?", slices.Collect(maps.Keys(wanted))).Pluck("digest", &known).Error; err != nil {
		return nil, err
	}
	for _, hash := range known {
		delete(wanted, hash)
	}
	return slices.Collect(maps.Values(wanted)), nil
}

func readConsumptionLogs(ctx context.Context, h consumptionDay, logs []consumptionLogRow, p *consumptionPage) error {
	calls := map[int64]upstreamCancellationLog{}
	var ids []int64
	for _, l := range logs {
		if v, ok := decodeUpstreamCancellation(l.Log); ok {
			calls[int64(l.Id)] = v
			ids = append(ids, int64(l.Id))
		}
	}
	bindings, err := upstreamUsageBindings(ctx, ids)
	if err != nil {
		return err
	}
	for _, l := range logs {
		id := int64(l.Id)
		b, ok := bindings[id]
		if !ok {
			continue
		}
		if b.RequestID != l.RequestId || b.ChannelID != l.ChannelId {
			delete(bindings, id)
			continue
		}
		v := calls[id]
		if v.AdminInfo.Call.Scope == "" {
			v.AdminInfo.Call = b.call()
			calls[id] = v
		}
	}
	addresses, err := consumptionReceiptAddresses(ctx, calls, logs)
	if err != nil {
		return err
	}
	return p.logFacts(ctx, h, logs, ids, bindings, addresses)
}

// Rebuilds use the recorded address and wait state, so they can read the
// persisted receipt without resolving the current channel credentials.
func (p *consumptionPage) logFacts(ctx context.Context, h consumptionDay, logs []consumptionLogRow, ids []int64, bindings map[int64]UpstreamUsageBinding, addresses map[int64]string) error {
	receipts, err := upstreamUsageReceipts(ctx, ids)
	if err != nil {
		return err
	}
	for _, l := range logs {
		id := int64(l.Id)
		_, bound := bindings[id]
		r, found := receipts[id]
		var receipt *UpstreamUsageReceipt
		if found && r.ChannelID == l.ChannelId && r.RequestID == l.RequestId {
			receipt = &r
		}
		f, err := l.fact(l.TokenId, receipt)
		if f != nil {
			if l.PromptMissing {
				f.Line.Usage.PromptTokens = nil
			}
			if l.CompletionMissing {
				f.Line.Usage.CompletionTokens = nil
			}
			f.Address = addresses[id]
			if f.Line.Interrupted && (bound || f.Address != "") && receipt == nil && f.Line.Upstream.Input == nil {
				f.Line.Waiting |= waitReceipt
			}
		}
		p.record(h, l.UserId, id, l.RequestId, f, err)
	}
	return nil
}

func consumptionBatchJobs(q *gorm.DB, start, end int64) *gorm.DB {
	return q.Where("(upstream_status = 'completed' AND completed_at >= ? AND completed_at < ?) OR (upstream_status = 'cancelled' AND cancelled_at >= ? AND cancelled_at < ?) OR (upstream_status = 'failed' AND failed_at >= ? AND failed_at < ?) OR (upstream_status = 'expired' AND expires_at >= ? AND expires_at < ?)", start, end, start, end, start, end, start, end)
}

func readConsumptionBatch(db *gorm.DB, h consumptionDay, limit int) (consumptionPage, error) {
	var p consumptionPage
	cursor := h.Cursor
	var job BatchJob
	q := db.Where("id > ?", cursor.Reference)
	if cursor.RowID > 0 {
		q = db.Where("id = ?", cursor.Reference)
	}
	start, end := h.Day, h.Day+billingReportDaySeconds
	if h.PublishedAt != 0 {
		q = q.Select("id")
	}
	res := consumptionBatchJobs(q, start, end).Order("id").Limit(1).Find(&job)
	if res.Error != nil {
		return p, res.Error
	}
	if res.RowsAffected == 0 {
		if cursor.RowID > 0 {
			return p, errConsumptionEvidence
		}
		p.Done = true
		return p, nil
	}
	cursor.Reference = job.Id
	nextJob := consumptionCursor{Reference: job.Id}
	var lines []consumptionBatchRow
	q = db.Model(&BatchJobLine{}).Select(consumptionBatchColumns).Where("job_id = ? AND id > ?", job.Id, cursor.RowID).Order("id").Limit(limit)
	q = q.Where("status=?", "completed")
	if h.PublishedAt != 0 {
		q = q.Select("id,job_id,custom_id")
	}
	if err := q.Find(&lines).Error; err != nil {
		return p, err
	}
	p.Next = nextJob
	if len(lines) == limit {
		cursor.RowID = lines[len(lines)-1].Id
		p.Next = cursor
	}
	if h.PublishedAt != 0 {
		if err := loadNewConsumption(db.Model(&BatchJobLine{}).Select(consumptionBatchColumns), &lines, func(l consumptionBatchRow) (int64, []any) { return l.Id, []any{"batch", l.JobId, l.CustomId} }); err != nil {
			return p, err
		}
		if len(lines) > 0 {
			if err := db.Where("id=?", job.Id).Take(&job).Error; err != nil {
				return p, err
			}
		}
	}
	p.batch(h, job, lines)
	return p, nil
}

func readConsumptionTasks(ctx context.Context, h consumptionDay, records []consumptionTaskRow, p *consumptionPage) error {
	rows := make([]consumptionTask, len(records))
	for i := range records {
		rows[i] = records[i].task()
	}
	legacy, modes, err := consumptionTaskAdjustments(ctx, h.Day, rows)
	if err != nil {
		return err
	}
	for i := range rows {
		t := &rows[i]
		f, err := consumptionFromTask(t, legacy[t.ID])
		if f != nil && err == nil {
			if mode := modes[t.ID]; mode != "" {
				f.Mode = mode
				if mode == BillingReconciliationModeToken {
					f.Line.Customer.TaskTokens = common.GetPointer(int64(t.PrivateData.AsyncBilling.ActualTokens))
				}
			}
			if t.image != nil && t.BillingState == TaskBillingStateSettled && f.Mode != BillingReconciliationModePerCall && f.Unit == "token" {
				f.Line.readImageUsage(t.image)
			}
		}
		p.record(h, t.UserId, t.ID, "", f, err)
	}
	return nil
}

// The last hourly settlement and funds closure can commit together.
// Observe both in one statement, including when completing a reservation.
func readConsumptionHours(db *gorm.DB, h consumptionDay, ids []int64, p *consumptionPage) error {
	if len(ids) == 0 {
		return nil
	}
	var rows []struct {
		ArkPrefixCacheHour
		QuotaMissing bool
		Cache        ArkPrefixCache `gorm:"embedded;embeddedPrefix:owner_"`
	}
	err := db.Table("ark_prefix_cache_hours AS h").
		Select("h.id,h.cache_id,h.hour_start,h.tokens,h.settled_at,h.quota,h.quota IS NULL AS quota_missing,"+
			"c.id AS owner_id,c.user_id AS owner_user_id,c.token_id AS owner_token_id,c.channel_id AS owner_channel_id,"+
			"c.model AS owner_model,c.endpoint AS owner_endpoint,c.username AS owner_username,c.token_name AS owner_token_name,"+
			"c.storage_expr AS owner_storage_expr,c.funds_closed_at AS owner_funds_closed_at").
		Joins("LEFT JOIN ark_prefix_caches AS c ON c.id=h.cache_id").
		Where("h.id IN ?", ids).Order("h.id").Find(&rows).Error
	if err != nil {
		return err
	}
	for i := range rows {
		row := &rows[i]
		f, err := consumptionFromArk(row.Cache, &row.ArkPrefixCacheHour, nil, row.QuotaMissing)
		p.record(h, row.Cache.UserID, row.ID, row.CacheID, f, err)
	}
	return nil
}
