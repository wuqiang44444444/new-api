package model

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSynchronousFundingRollbackAndStatementGap(t *testing.T) {
	db, _, _ := setupBillingReportTest(t)
	require.NoError(t, db.AutoMigrate(&UserSubscription{}))
	require.NoError(t, db.Model(&User{}).Where("id=?", 7).Update("quota", 500).Error)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	params := RecordConsumeLogParams{Quota: 120, Other: NewLogOther()}
	sub := UserSubscription{UserId: 7, AmountTotal: 1000, AmountUsed: 50}
	require.NoError(t, db.Create(&sub).Error)

	// An unrelated account cannot use the subscription, even at zero delta.
	for _, hold := range []int{50, 120} {
		attempted, err := RecordSynchronousConsume(ctx, 8, sub.Id, hold, true, params, nil)
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		require.False(t, attempted)
	}
	// A failed wallet update after a successful insert cannot leak the log.
	attempted, err := RecordSynchronousConsume(ctx, 8, 0, 0, true, params, nil)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.False(t, attempted)
	switch db.Dialector.Name() {
	case "postgres":
		require.NoError(t, db.Exec("CREATE FUNCTION skip_consumption() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NULL; END $$").Error)
		require.NoError(t, db.Exec("CREATE TRIGGER reject_consume BEFORE INSERT ON logs FOR EACH ROW EXECUTE PROCEDURE skip_consumption()").Error)
	case "sqlite":
		require.NoError(t, db.Exec("CREATE TRIGGER reject_consume BEFORE INSERT ON logs BEGIN SELECT RAISE(IGNORE); END").Error)
	case "mysql":
		// MySQL does not support CREATE TRIGGER as a prepared statement.
		pool, err := db.DB()
		require.NoError(t, err)
		_, err = pool.ExecContext(t.Context(), "CREATE TRIGGER reject_consume BEFORE INSERT ON logs FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='rejected'")
		require.NoError(t, err)
	default:
		t.Fatal("unsupported test database")
	}
	for _, id := range []int{0, sub.Id} {
		attempted, err = RecordSynchronousConsume(ctx, 7, id, 50, true, params, nil)
		require.ErrorIs(t, err, ErrSynchronousLogRejected)
		require.False(t, attempted)
	}
	var user User
	require.NoError(t, db.First(&user, 7).Error)
	assert.EqualValues(t, 500, user.Quota)
	assert.Zero(t, user.UsedQuota)
	assert.Zero(t, user.RequestCount)
	require.NoError(t, db.First(&sub, sub.Id).Error)
	assert.EqualValues(t, 50, sub.AmountUsed)
	var logs int64
	require.NoError(t, db.Model(&Log{}).Count(&logs).Error)
	assert.Zero(t, logs)
	require.ErrorIs(t, checkStatementGaps(db, 7, naturalMonthStartAt(common.GetTimestamp())), ErrBillingStatementSourceIncomplete)
}
