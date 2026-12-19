package model

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// A withdrawn day belongs to its rebuild, not to the missing-day scanner.
// The original non-log cursor stays on the head throughout the rebuild.
const consumptionWithdrawn = -1

type consumptionRebuild struct {
	ID                                 int64
	Day                                int64  `gorm:"index"`
	ActiveDay                          *int64 `gorm:"uniqueIndex"`
	Actor                              int
	Status                             string `gorm:"size:16;index"`
	Failure                            string `gorm:"size:24"`
	CreatedAt, StartedAt, FinishedAt   int64
	PreviousPublication, PreviousRetry int64
	PreviousSource                     int
	AfterIdentity                      int64
}

type ConsumptionRebuildStatus struct {
	RebuildID      int64  `json:"rebuild_id,omitempty"`
	RebuildStatus  string `json:"rebuild_status,omitempty"`
	RebuildFailure string `json:"rebuild_failure,omitempty"`
}

func (j consumptionRebuild) public() ConsumptionRebuildStatus {
	return ConsumptionRebuildStatus{j.ID, j.Status, j.Failure}
}

func SubmitConsumptionRebuild(ctx context.Context, actor int, day int64) (ConsumptionRebuildStatus, error) {
	if day <= 0 || day != consumptionDate(day) || day >= consumptionDate(common.GetTimestamp()) {
		return ConsumptionRebuildStatus{}, ErrConsumptionChanged
	}
	return queueConsumptionRebuild(DB.WithContext(ctx), actor, day)
}

func queueConsumptionRebuild(db *gorm.DB, actor int, day int64) (ConsumptionRebuildStatus, error) {
	var job consumptionRebuild
	err := db.Transaction(func(tx *gorm.DB) error {
		m, err := lockBillingStatementMaintenanceTx(tx.Statement.Context, tx)
		if err != nil {
			return err
		}
		if m.Enabled || BillingStatementsPaused() || !DailyReportSourceSupported() {
			return ErrBillingStatementMaintenanceActive
		}
		var user User
		if err := tx.Select("id,role,status").Where("id=?", actor).Limit(1).Find(&user).Error; err != nil {
			return err
		}
		if actor <= 0 || user.Role != common.RoleRootUser || user.Status != common.UserStatusEnabled {
			return ErrConsumptionScope
		}
		var h consumptionDay
		if err := lockForUpdate(tx).Where("day=?", day).Limit(1).Find(&h).Error; err != nil {
			return err
		}
		if err := lockForUpdate(tx).Where("active_day=?", day).Limit(1).Find(&job).Error; err != nil || job.ID != 0 {
			return err
		}
		job = consumptionRebuild{Day: day, ActiveDay: &day, Actor: actor, Status: "queued", PreviousPublication: h.PublishedAt, PreviousSource: h.Source, PreviousRetry: h.RetryAt}
		if h.PublishedAt == 0 {
			if h.Source != consumptionWithdrawn {
				return ErrConsumptionChanged
			}
			var prior consumptionRebuild
			if err := lockForUpdate(tx).Where("day=?", day).Order("id DESC").Take(&prior).Error; err != nil {
				return err
			}
			if prior.Status != "failed" || prior.PreviousPublication == 0 {
				return ErrConsumptionChanged
			}
			job.PreviousPublication, job.PreviousSource, job.PreviousRetry = prior.PreviousPublication, prior.PreviousSource, prior.PreviousRetry
		}
		if err := tx.Create(&job).Error; err != nil {
			return err
		}
		return tx.Model(&h).Updates(map[string]any{"published_at": 0, "source": consumptionWithdrawn, "retry_at": 0}).Error
	})
	return job.public(), err
}

// Keep transient status out of report version pins and exported snapshots.
func (r ConsumptionReader) RebuildStatuses(ctx context.Context, calendar []ConsumptionDate) error {
	if len(calendar) == 0 {
		return nil
	}
	db := r.db.WithContext(ctx)
	latest := db.Model(&consumptionRebuild{}).Select("MAX(id)").Where("day BETWEEN ? AND ?", calendar[0].Day, calendar[len(calendar)-1].Day).Group("day")
	var jobs []consumptionRebuild
	if err := db.Select("id,day,status,failure").Where("id IN (?)", latest).Find(&jobs).Error; err != nil {
		return err
	}
	for _, j := range jobs {
		i := (j.Day - calendar[0].Day) / billingReportDaySeconds
		if i >= 0 && i < int64(len(calendar)) && calendar[i].Day == j.Day {
			if (calendar[i].Status == "published") != (j.Status == "published") {
				return ErrConsumptionChanged
			}
			calendar[i].ConsumptionRebuildStatus = j.public()
		}
	}
	return nil
}

func (w consumptionWorker) runRebuild(ctx context.Context, deadline time.Time) (bool, error) {
	var j consumptionRebuild
	err := w.batch(ctx, 0, func(ctx context.Context) error {
		return usageReportMainDB(ctx).WithContext(ctx).Where("status IN ?", []string{"queued", "running"}).Order("id").Limit(1).Find(&j).Error
	})
	if err != nil || j.ID == 0 {
		return false, err
	}
	limit := dailyReportWriteBatchSize(ctx, dailyReportReadBatchSize(ctx, 500))
	for time.Now().Before(deadline) {
		var rows []consumptionFact
		if j.Status == "running" {
			err = w.batch(ctx, 0, func(ctx context.Context) error {
				if !time.Now().Before(deadline) {
					return ErrDailyReportDeferred
				}
				var e error
				rows, e = j.read(ctx, limit)
				return e
			})
		}
		next := j
		if err == nil {
			err = w.commit(ctx, UsageReportTaskType, j.Day, limit, func(tx *gorm.DB, head consumptionDay) error {
				var current consumptionRebuild
				if err := lockForUpdate(tx).Where("id=?", j.ID).Take(&current).Error; err != nil {
					return err
				}
				if current.ActiveDay == nil || current.Status != j.Status || current.AfterIdentity != j.AfterIdentity || head.Source != consumptionWithdrawn || head.PublishedAt != 0 {
					return ErrDailyReportDeferred
				}
				if j.Status == "queued" || len(rows) < limit {
					// A published day must already have a partition. This check
					// never admits DDL or defers indefinitely on a missing leaf.
					if e := ensureConsumptionMonth(tx, j.Day, nil); e != nil {
						if errors.Is(e, ErrDailyReportResourcePressure) {
							return errConsumptionPartition
						}
						return e
					}
				}
				if j.Status == "queued" {
					// Remove only derived groups. The details retain the exact set of
					// source identities, historical price references and pending fields.
					var groups []consumptionDaily
					if err := tx.Where("day=?", j.Day).Limit(limit).Find(&groups).Error; err != nil {
						return err
					}
					if len(groups) > 0 {
						if err := tx.Where("day=?", j.Day).Delete(&groups).Error; err != nil {
							return err
						}
					}
					if len(groups) == limit {
						return nil
					}
					next.Status = "running"
					next.StartedAt = common.GetTimestamp()
				} else {
					if err := next.write(tx, rows); err != nil {
						return err
					}
					if len(rows) < limit {
						next.Status = "published"
						next.ActiveDay = nil
						next.FinishedAt = common.GetTimestamp()
						head.PublishedAt = max(j.PreviousPublication+1, next.FinishedAt)
						head.Source, head.RetryAt = j.PreviousSource, j.PreviousRetry
						if err := tx.Save(&head).Error; err != nil {
							return err
						}
					}
				}
				return tx.Save(&next).Error
			})
		}
		if err != nil {
			if stopConsumptionPass(ctx, err) {
				return true, err
			}
			reason := "unavailable"
			if errors.Is(err, errConsumptionConflict) || errors.Is(err, errConsumptionEvidence) {
				reason = "coverage"
			}
			return true, w.commit(ctx, UsageReportTaskType, j.Day, 1, func(tx *gorm.DB, head consumptionDay) error {
				var failed consumptionRebuild
				if e := lockForUpdate(tx).Where("id=?", j.ID).Take(&failed).Error; e != nil || failed.ActiveDay == nil {
					return e
				}
				var ownership *rebuildOwnershipError
				if errors.As(err, &ownership) {
					// Previously sealed downloads check this same evidence.
					issue := ownership.issue
					changes := consumptionChanges{day: j.Day, source: issue.Source, exceptions: []consumptionException{issue}, revisions: map[int]consumptionRevision{}}
					if e := changes.flush(tx); e != nil {
						return e
					}
				}
				failed.Status, failed.Failure, failed.ActiveDay, failed.FinishedAt = "failed", reason, nil, common.GetTimestamp()
				if e := tx.Save(&failed).Error; e != nil {
					return e
				}
				return tx.Model(&head).Update("retry_at", failed.FinishedAt).Error
			})
		}
		j = next
		if j.ActiveDay == nil {
			break
		}
	}
	return true, nil
}
