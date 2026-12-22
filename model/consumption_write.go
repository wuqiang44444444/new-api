package model

import (
	"maps"
	"reflect"
	"slices"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type consumptionRevision struct {
	Day              int64 `gorm:"primaryKey;autoIncrement:false"`
	UserID           int   `gorm:"primaryKey;autoIncrement:false"` // 0 is the upstream view only
	Revision         int64
	UpstreamRevision int64
}

// A range gap retains only the source coordinates, never a business payload.
type consumptionException struct {
	Day      int64  `gorm:"primaryKey;autoIncrement:false"`
	Source   int    `gorm:"primaryKey;autoIncrement:false"`
	SourceID int64  `gorm:"primaryKey;autoIncrement:false"`
	Digest   string `gorm:"size:64;primaryKey"`
	UserID   int    `gorm:"primaryKey;autoIncrement:false"`
	Level    string `gorm:"size:12"`
	Reason   string `gorm:"size:32;primaryKey"`
}

type consumptionChanges struct {
	day        int64
	source     int
	pending    bool
	exceptions []consumptionException
	groups     map[consumptionGroup]*consumptionDaily
	revisions  map[int]consumptionRevision
}

func (c *consumptionChanges) changed(user int, customer, upstream bool) {
	r := c.revisions[user]
	if customer {
		r.Revision = 1
	}
	if upstream {
		r.UpstreamRevision = 1
	}
	c.revisions[user] = r
}

func (c *consumptionChanges) apply(tx *gorm.DB, old, next consumptionDetail) error {
	if c.groups == nil {
		c.groups = make(map[consumptionGroup]*consumptionDaily)
	}
	g := next.Group
	group := c.groups[g]
	if group == nil {
		group = &consumptionDaily{}
		q := g.scope(lockForUpdate(tx), next.Day).Limit(1).Find(group)
		if q.Error != nil {
			return q.Error
		}
		if q.RowsAffected == 0 {
			if old.IdentityID != 0 {
				return errConsumptionConflict
			}
			*group = g.daily(next.Day)
		}
		c.groups[g] = group
	}
	if c.source == consumptionHours && next.customerRow() {
		if err := changeTotal(&group.StorageQuota, old.FinalQuota, next.FinalQuota); err != nil {
			return err
		}
	}
	if err := group.apply(old, next); err != nil {
		return err
	}
	upstream := !reflect.DeepEqual(old.Upstream, next.Upstream) || old.UpstreamFinishedAt != next.UpstreamFinishedAt || old.Waiting&waitReceipt != next.Waiting&waitReceipt
	customer := next.customerRow() && (old.IdentityID == 0 || old.Waiting&waitSettlement != next.Waiting&waitSettlement)
	if customer || upstream {
		c.changed(g.UserID, customer, upstream)
	}

	return nil
}

func (c *consumptionChanges) flush(tx *gorm.DB) error {
	if len(c.exceptions) > 0 {
		// Only newly visible issues invalidate a reader. Use the actual set of
		// keys instead of affected-row counts (MySQL can count a duplicate).
		ids := make([]int64, 0, len(c.exceptions))
		digests := make([]string, 0, len(c.exceptions))
		for _, issue := range c.exceptions {
			ids = append(ids, issue.SourceID)
			digests = append(digests, issue.Digest)
		}
		var existing []consumptionException
		if err := tx.Where("day = ? AND source = ? AND source_id IN ? AND digest IN ?", c.day, c.source, ids, digests).Find(&existing).Error; err != nil {
			return err
		}
		seen := map[consumptionException]bool{}
		for _, issue := range existing {
			seen[issue] = true
		}
		var added []consumptionException
		for _, issue := range c.exceptions {
			key := issue
			if seen[key] {
				continue
			}
			seen[key] = true

			added = append(added, issue)
			c.changed(issue.UserID, true, true)
		}
		if len(added) > 0 {
			if err := tx.Create(&added).Error; err != nil {
				return err
			}
		}
	}
	upsert := clause.OnConflict{UpdateAll: true}
	if len(c.groups) > 0 {
		rows := slices.Collect(maps.Values(c.groups))
		if err := tx.Clauses(upsert).Create(&rows).Error; err != nil {
			return err
		}
	}
	if len(c.revisions) > 0 {
		users := slices.Collect(maps.Keys(c.revisions))
		var revisions []consumptionRevision
		if err := tx.Where("day = ? AND user_id IN ?", c.day, users).Find(&revisions).Error; err != nil {
			return err
		}
		for i, r := range revisions {
			change := c.revisions[r.UserID]
			revisions[i].Revision += change.Revision
			revisions[i].UpstreamRevision += change.UpstreamRevision
			delete(c.revisions, r.UserID)
		}
		for user, r := range c.revisions {
			r.Day = c.day
			r.UserID = user
			revisions = append(revisions, r)
		}
		return tx.Clauses(upsert).Create(&revisions).Error
	}
	return nil
}

// The worker holds the task lease and day head for this entire transaction.
// Read only this page's business identities, then the matching detail keys.
func (c *consumptionChanges) write(tx *gorm.DB, inputs []consumptionFact) error {
	c.revisions = map[int]consumptionRevision{}
	ids := map[string]consumptionIdentity{}
	facts := map[string]consumptionFact{}
	for _, f := range inputs {
		if !c.pending && f.SkipCharge && f.Line.Waiting == 0 {
			continue
		}
		id, err := f.identity()
		if err != nil || id.Day != c.day || !consumptionSourceMatches(c.source, f.Key[0]) {
			c.exceptions = append(c.exceptions, consumptionException{Day: c.day, Source: c.source, SourceID: f.Line.SourceID, UserID: max(0, f.Line.Group.UserID), Digest: id.Digest, Level: "range", Reason: "evidence"})
			continue
		}
		if _, exists := ids[id.Digest]; exists {
			continue
		}
		ids[id.Digest] = id
		facts[id.Digest] = f
	}
	if len(ids) == 0 {
		return c.flush(tx)
	}
	var existing []consumptionIdentity
	if err := tx.Where("digest IN ?", slices.Collect(maps.Keys(ids))).Find(&existing).Error; err != nil {
		return err
	}
	if c.pending {
		ids = map[string]consumptionIdentity{}
		for _, id := range existing {
			if id.Day == c.day {
				ids[id.Digest] = id
			}
		}
	} else {
		for _, id := range existing {
			delete(ids, id.Digest)
		}
		if err := internConsumption(tx, "digest", ids, func(id consumptionIdentity) string { return id.Digest }, func(a, b consumptionIdentity) bool { return a.BusinessKey == b.BusinessKey }); err != nil {
			return err
		}
	}
	if len(ids) == 0 {
		return c.flush(tx)
	}
	opens := map[int64]consumptionOpen{}
	known := map[int64]consumptionDetail{}
	if c.pending {
		var keys []int64
		for _, id := range ids {
			keys = append(keys, id.ID)
		}
		var items []consumptionOpen
		if err := tx.Where("day=? AND source=? AND identity_id IN ?", c.day, c.source, keys).Find(&items).Error; err != nil {
			return err
		}
		for _, item := range items {
			opens[item.IdentityID] = item
		}
		var lines []consumptionDetail
		if err := lockForUpdate(tx).Where("day=? AND identity_id IN ?", c.day, keys).Find(&lines).Error; err != nil {
			return err
		}
		for _, l := range lines {
			known[l.IdentityID] = l
		}
	}
	var inserts []consumptionFact
	for digest, id := range ids {
		f := facts[digest]
		l := &f.Line
		l.Day, l.IdentityID = id.Day, id.ID
		if c.pending {
			item, open := opens[id.ID]
			if !open || item.SourceID != l.SourceID {
				continue
			}
			old, hasLine := known[id.ID]
			owner, app := item.UserID, item.AppID
			if hasLine {
				owner, app = old.Group.UserID, old.Group.AppID
			}
			if owner != l.Group.UserID || app != l.Group.AppID {
				c.exceptions = append(c.exceptions, consumptionException{Day: c.day, Source: c.source, SourceID: item.SourceID, UserID: owner, Level: "range", Digest: digest, Reason: "ownership"})
				continue
			}
			if hasLine {
				next := fillConsumption(old, f)
				if next.Waiting == old.Waiting {
					continue
				}
				if err := updateConsumption(tx, &next); err != nil {
					return err
				}
				if err := c.apply(tx, old, next); err != nil {
					return err
				}
				if next.Waiting != 0 {
					continue
				}
			} else if l.Waiting&waitSettlement != 0 {
				continue
			}
			if err := tx.Delete(&item).Error; err != nil {
				return err
			}
			if hasLine {
				continue
			}
			c.changed(owner, true, false)
		}
		reserve := l.Waiting&waitSettlement != 0 && (f.Mode == "" || f.Unit == "" || f.SkipCharge)
		if l.Waiting != 0 {
			item := consumptionOpen{Day: c.day, Source: c.source, IdentityID: id.ID, SourceID: l.SourceID}
			if reserve {
				item.UserID, item.AppID = l.Group.UserID, l.Group.AppID
				c.changed(item.UserID, true, false)
			}
			if err := tx.Create(&item).Error; err != nil {
				return err
			}
		}
		if reserve || f.SkipCharge {
			continue
		}
		inserts = append(inserts, f)
	}
	if len(inserts) > 0 {
		if err := resolveConsumption(tx, inserts); err != nil {
			return err
		}
		rows := make([]consumptionDetail, 0, len(inserts))
		for _, f := range inserts {
			if err := c.apply(tx, consumptionDetail{}, f.Line); err != nil {
				return err
			}
			rows = append(rows, f.Line)
		}
		if err := tx.Create(&rows).Error; err != nil {
			return err
		}
	}
	return c.flush(tx)
}

func updateConsumption(tx *gorm.DB, line *consumptionDetail) error {
	q := tx.Model(&consumptionDetail{}).Where("day = ? AND identity_id = ?", line.Day, line.IdentityID).Select("*").Updates(line)
	if q.Error != nil {
		return q.Error
	}
	if q.RowsAffected != 1 {
		return errConsumptionConflict
	}
	return nil
}
