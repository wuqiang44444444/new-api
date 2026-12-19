package model

import (
	"context"

	"github.com/QuantumNous/new-api/common"
)

// Select recipients only for the published delivery date. Missing dates,
// historical backfill and already-open mail keys do not generate a send.
func ConsumptionMailUsers(ctx context.Context, day int64, after, limit int) ([]User, error) {
	db := DB.WithContext(ctx)
	queued := db.Model(&ResourceAlertEpisode{}).Select("mail_user_id").Where("opened_at=? AND resource=?", day, PersonalUsageReportMail)
	active := db.Table("consumption_revisions r").Select("r.user_id").Joins("JOIN consumption_days d ON d.day=r.day AND d.published_at>0").Where("r.day=? AND r.user_id>0", day)
	// Exclude restricted owners before LIMIT so they cannot occupy every slot.
	active = active.Where("NOT EXISTS (SELECT 1 FROM consumption_exceptions e WHERE e.day=r.day AND (e.user_id=0 OR e.user_id=r.user_id) AND e.level=? AND e.reason=?)", "range", "ownership")
	var users []User
	err := db.Select("id,email,setting").Where("id>?", after).Where("id IN (?) AND id NOT IN (?) AND status=? AND email<>''", active, queued, common.UserStatusEnabled).Order("id").Limit(limit).Find(&users).Error
	return users, err
}
