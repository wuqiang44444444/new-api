package model

import (
	"context"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type rebuildOwnershipError struct{ issue consumptionException }

func (e *rebuildOwnershipError) Error() string { return "report ownership changed" }
func (e *rebuildOwnershipError) Unwrap() error { return errConsumptionConflict }

// Walk the original membership once, in primary key order. Reading the
// entire source day again would admit late arrivals past the T+2 boundary.
func (j consumptionRebuild) read(ctx context.Context, limit int) ([]consumptionFact, error) {
	db := usageReportMainDB(ctx).WithContext(ctx)
	var lines []struct {
		Line        consumptionDetail `gorm:"embedded"`
		BusinessKey string
	}
	err := db.Table("consumption_details AS d").Select("d.*,i.business_key").
		Joins("LEFT JOIN consumption_identities i ON i.id=d.identity_id AND i.day=d.day").
		Where("d.day=? AND d.identity_id>?", j.Day, j.AfterIdentity).Order("d.identity_id").Limit(limit).Scan(&lines).Error
	if err != nil || len(lines) == 0 {
		return nil, err
	}
	ids := map[int][]int64{}
	logKeys := map[int64]string{}
	var sessions []string
	var receiptIDs []int64
	for _, item := range lines {
		var key []common.RawMessage
		var kind string
		if common.UnmarshalJsonStr(item.BusinessKey, &key) != nil || len(key) < 2 || common.Unmarshal(key[0], &kind) != nil {
			return nil, errConsumptionEvidence
		}
		source := consumptionSourceForKey(kind)
		switch source {
		case 0:
			return nil, errConsumptionEvidence
		case consumptionLogs:
			logKeys[item.Line.SourceID] = item.BusinessKey
			if item.Line.ReceiptIncluded {
				receiptIDs = append(receiptIDs, item.Line.SourceID)
			}
		case consumptionSessions:
			var id string
			if common.Unmarshal(key[1], &id) != nil {
				return nil, errConsumptionEvidence
			}
			sessions = append(sessions, id)
			continue
		}
		ids[source] = append(ids[source], item.Line.SourceID)
	}
	var p consumptionPage
	if logs := ids[consumptionLogs]; len(logs) > 0 {
		scope := archiveLogScope{sourceIDs: logs, filter: LogFilter{Type: LogTypeConsume}, preserveLogNulls: true}
		end := j.Day + billingReportDaySeconds
		src, closeRead, e := archiveReadDB(context.WithValue(ctx, archiveLogScopeKey{}, scope), usageReportLogDB(ctx), j.Day, end-1, 0)
		if e != nil {
			return nil, e
		}
		var rows []consumptionLogRow
		e = src.Model(&Log{}).Select(consumptionLogColumns).Where("id IN ? AND created_at>=? AND created_at<? AND type=?", logs, j.Day, end, LogTypeConsume).Find(&rows).Error
		closeRead()
		if e != nil {
			return nil, e
		}
		if e = p.logFacts(ctx, consumptionDay{Day: j.Day, Source: consumptionLogs}, rows, receiptIDs, nil, nil); e != nil {
			return nil, e
		}
	}
	if tasks := ids[consumptionTasks]; len(tasks) > 0 {
		var rows []consumptionTaskRow
		if err = db.Model(&Task{}).Select(consumptionTaskColumns).Where("id IN ?", tasks).Find(&rows).Error; err != nil {
			return nil, err
		}
		if err = readConsumptionTasks(ctx, consumptionDay{Day: j.Day, Source: consumptionTasks}, rows, &p); err != nil {
			return nil, err
		}
	}
	if batches := ids[consumptionBatches]; len(batches) > 0 {
		if err = readConsumptionBatchLines(db, j.Day, batches, &p); err != nil {
			return nil, err
		}
	}
	if len(sessions) > 0 {
		var caches []consumptionSessionRow
		if err = db.Model(&ArkPrefixCache{}).Select(consumptionSessionColumns).Where("id IN ?", sessions).Find(&caches).Error; err != nil {
			return nil, err
		}
		delivered, e := consumptionSessionLogs(ctx, caches)
		if e != nil {
			return nil, e
		}
		for _, cache := range caches {
			f, e := consumptionFromArk(cache.ArkPrefixCache, nil, delivered[cache.ID], cache.QuotaMissing)
			p.record(consumptionDay{Day: j.Day, Source: consumptionSessions}, cache.UserID, 0, cache.ID, f, e)
		}
	}
	if err = readConsumptionHours(db, consumptionDay{Day: j.Day, Source: consumptionHours}, ids[consumptionHours], &p); err != nil {
		return nil, err
	}
	if len(p.Exceptions) != 0 || len(p.Rows) != len(lines) {
		return nil, errConsumptionEvidence
	}
	facts := make(map[string]consumptionFact, len(lines))
	for _, f := range p.Rows {
		id, e := f.identity()
		if e != nil || id.Day != j.Day || f.SkipCharge {
			return nil, errConsumptionEvidence
		}
		key := id.BusinessKey
		if consumptionSourceMatches(consumptionLogs, f.Key[0]) {
			key = logKeys[f.Line.SourceID]
		}
		facts[key] = f
	}
	for i, item := range lines {
		old := item.Line
		f, ok := facts[item.BusinessKey]
		if !ok {
			return nil, errConsumptionEvidence
		}
		// A session can move from its inline inference log to the
		// delivered log without changing the registered business key.
		delivered := f.Key[0] == "session" && old.SourceID == 0 && f.Line.SourceID > 0
		if !delivered && f.Line.SourceID != old.SourceID {
			return nil, errConsumptionConflict
		}
		if f.Line.Group.UserID != old.Group.UserID || f.Line.Group.AppID != old.Group.AppID || f.Line.Group.Test != old.Group.Test {
			source := consumptionSourceForKey(f.Key[0])
			return nil, &rebuildOwnershipError{consumptionException{Day: j.Day, Source: source, SourceID: old.SourceID, Digest: consumptionDigest(item.BusinessKey), UserID: old.Group.UserID, Level: "range", Reason: "ownership"}}
		}
		if consumptionSourceMatches(consumptionLogs, f.Key[0]) {
			id, e := f.identity()
			if e != nil || id.BusinessKey != item.BusinessKey || (old.ReceiptIncluded && !f.Line.ReceiptIncluded) {
				return nil, errConsumptionEvidence
			}
		}
		delete(facts, item.BusinessKey)
		// Open settlements and receipts are completed only by the regular
		// wait-list writer. Never consume or recreate a wait here.
		if old.Waiting != 0 {
			if old.Waiting == waitReceipt {
				old.FinalQuota, old.OriginalQuota = f.Line.FinalQuota, f.Line.OriginalQuota
			}
			f.Line = old
		} else if f.Line.Waiting != 0 {
			return nil, errConsumptionConflict
		}
		f.Line.Day, f.Line.IdentityID = j.Day, old.IdentityID
		f.Line.PricingSnapshotID = old.PricingSnapshotID
		f.Line.Group.AddressID = old.Group.AddressID
		f.Expression, f.ExpressionRecorded = "", true
		p.Rows[i] = f
	}
	return p.Rows, nil
}

func (j *consumptionRebuild) write(tx *gorm.DB, rows []consumptionFact) error {
	if len(rows) == 0 {
		return nil
	}
	resolved := make([]consumptionFact, 0, len(rows))
	for _, f := range rows {
		if f.Line.Waiting == 0 {
			resolved = append(resolved, f)
		}
	}
	if err := resolveConsumption(tx, resolved); err != nil {
		return err
	}
	changes := consumptionChanges{day: j.Day, revisions: map[int]consumptionRevision{}}
	details := make([]consumptionDetail, 0, len(resolved))
	for _, f := range rows {
		if f.Line.Waiting == 0 {
			address := f.Line.Group.AddressID
			f = resolved[len(details)]
			f.Line.Group.AddressID = address
			details = append(details, f.Line)
		} else if f.Line.Waiting == waitReceipt {
			if err := tx.Model(&consumptionDetail{}).Where("day=? AND identity_id=?", j.Day, f.Line.IdentityID).Updates(map[string]any{
				"final_quota": f.Line.FinalQuota, "original_quota": f.Line.OriginalQuota,
			}).Error; err != nil {
				return err
			}
		}
		changes.source = consumptionSourceForKey(f.Key[0])
		if err := changes.apply(tx, consumptionDetail{}, f.Line); err != nil {
			return err
		}
		j.AfterIdentity = f.Line.IdentityID
	}
	if len(details) > 0 {
		if err := tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&details).Error; err != nil {
			return err
		}
	}
	// Republishing changes the day pin for every reader. Keep existing
	// per-user revisions for subsequent incremental completions.
	changes.revisions = nil
	return changes.flush(tx)
}
