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
		q := db.Model(&Task{}).Where("finish_time >= ? AND finish_time < ? AND id > ?", start, end, h.Cursor.RowID).Order("id").Limit(limit)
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
			if err := loadNewConsumption(db.Model(&Task{}).Session(&gorm.Session{}), &rows, func(t consumptionTaskRow) (int64, []any) { return t.ID, []any{"task", t.ID} }); err != nil {
				return p, err
			}
		}
		if err := readConsumptionTasks(ctx, h, rows, &p); err != nil {
			return p, err
		}

	case consumptionBatches:
		return readConsumptionBatch(db, h, limit)
	case consumptionSessions, consumptionHours:
		var caches []ArkPrefixCache
		var hours []ArkPrefixCacheHour
		if h.Source == consumptionSessions {
			q := db.Where("inference_settled_at >= ? AND inference_settled_at < ? AND id > ?", start, end, h.Cursor.Reference).Order("id").Limit(limit)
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
				if err := loadNewConsumption(db, &caches, func(c ArkPrefixCache) (string, []any) { return c.ID, []any{"session", c.ID} }); err != nil {
					return p, err
				}
			}
		} else {
			q := db.Where("hour_start >= ? AND hour_start < ? AND id > ?", start, end, h.Cursor.RowID).Order("id").Limit(limit)
			if h.PublishedAt != 0 {
				q = q.Select("id,cache_id,hour_start")
			}
			if err := q.Find(&hours).Error; err != nil {
				return p, err
			}
			p.Done = len(hours) < limit
			if len(hours) > 0 {
				p.Next.RowID = hours[len(hours)-1].ID
			}
			if h.PublishedAt != 0 {
				if err := loadNewConsumption(db, &hours, func(hr ArkPrefixCacheHour) (int64, []any) { return hr.ID, []any{"storage", hr.CacheID, hr.HourStart} }); err != nil {
					return p, err
				}
			}
			ids := make([]string, 0, len(hours))
			for _, hour := range hours {
				ids = append(ids, hour.CacheID)
			}
			if len(ids) > 0 {
				if err := db.Where("id IN ?", ids).Find(&caches).Error; err != nil {
					return p, err
				}
			}
		}
		if err := readConsumptionCaches(ctx, h, caches, hours, &p); err != nil {
			return p, err
		}

	default:
		return p, errConsumptionEvidence
	}
	return p, nil
}

// The cursor is captured before filtering. Fetch full records for unseen keys only.
func loadNewConsumption[T any, K int64 | string](db *gorm.DB, rows *[]T, key func(T) (K, []any)) error {
	if len(*rows) == 0 {
		return nil
	}
	wanted := map[string]K{}
	for _, row := range *rows {
		id, k := key(row)
		raw, err := common.Marshal(k)
		if err != nil {
			return err
		}
		hash := consumptionDigest(string(raw))
		if _, ok := wanted[hash]; !ok {
			wanted[hash] = id
		}
	}
	var known []string
	if err := db.Model(&consumptionIdentity{}).Where("digest IN ?", slices.Collect(maps.Keys(wanted))).Pluck("digest", &known).Error; err != nil {
		return err
	}
	for _, hash := range known {
		delete(wanted, hash)
	}
	*rows = nil
	if len(wanted) == 0 {
		return nil
	}
	return db.Where("id IN ?", slices.Collect(maps.Values(wanted))).Order("id").Find(rows).Error
}

func readConsumptionLogs(ctx context.Context, h consumptionDay, logs []Log, p *consumptionPage) error {
	calls := map[int64]upstreamCancellationLog{}
	var ids []int64
	for _, l := range logs {
		if v, ok := decodeUpstreamCancellation(l); ok {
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
		f, err := consumptionFromLog(l, l.TokenId, receipt)
		if f != nil {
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
	var lines []BatchJobLine
	q = db.Where("job_id = ? AND id > ?", job.Id, cursor.RowID).Order("id").Limit(limit)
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
		if err := loadNewConsumption(db, &lines, func(l BatchJobLine) (int64, []any) { return l.Id, []any{"batch", l.JobId, l.CustomId} }); err != nil {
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
	rows := make([]Task, len(records))
	for i := range records {
		rows[i] = records[i].task()
	}
	legacy, err := legacyConsumptionCharges(ctx, h.Day, rows)
	if err != nil {
		return err
	}
	for i, t := range rows {
		f, err := consumptionFromTask(&rows[i], legacy[t.ID])
		p.record(h, t.UserId, t.ID, "", f, err)
	}
	return nil
}

func readConsumptionCaches(ctx context.Context, h consumptionDay, caches []ArkPrefixCache, hours []ArkPrefixCacheHour, p *consumptionPage) error {
	var delivered map[string]*Log
	if h.Source == consumptionSessions {
		var err error
		delivered, err = consumptionSessionLogs(ctx, caches)
		if err != nil {
			return err
		}
	}
	byID := make(map[string]ArkPrefixCache, len(caches))
	for _, cache := range caches {
		byID[cache.ID] = cache
		if h.Source == consumptionSessions {
			f, err := consumptionFromArk(cache, nil, delivered[cache.ID])
			p.record(h, cache.UserID, 0, cache.ID, f, err)
		}
	}
	for i, hour := range hours {
		cache := byID[hour.CacheID]
		f, err := consumptionFromArk(cache, &hours[i], nil)
		p.record(h, cache.UserID, hour.ID, hour.CacheID, f, err)
	}
	return nil
}
