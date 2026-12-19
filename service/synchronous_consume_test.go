package service

import (
	"context"
	"database/sql"
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func synchronousWalletFixture(t *testing.T, hold int) (*gin.Context, *relaycommon.RelayInfo) {
	t.Helper()
	truncate(t)
	const id = 72
	seedUser(t, id, 1000-hold)
	seedChannel(t, id)
	seedToken(t, id, id, "fixture-key", 1000-hold)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	ctx.Set(common.RequestIdKey, common.NewRequestId())
	info := &relaycommon.RelayInfo{UserId: id, TokenId: id, TokenKey: "fixture-key", BillingSource: BillingSourceWallet, FinalPreConsumedQuota: hold, ChannelMeta: &relaycommon.ChannelMeta{ChannelId: id}}
	info.Billing = &BillingSession{relayInfo: info, funding: &WalletFunding{userId: id, consumed: hold}, preConsumedQuota: hold, tokenConsumed: hold}
	return ctx, info
}

func TestSynchronousLogRejectionDoesNotCommitUnloggedAdjustment(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		hold, actual, booked int
		silent               bool
	}{
		{"trusted charge", 0, 150, 0, false}, {"additional charge", 100, 150, 100, false}, {"partial return", 100, 50, 50, false}, {"full return", 100, 0, 0, false},
		{"silent rejection", 0, 150, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, info := synchronousWalletFixture(t, tc.hold)
			// Reject every insert, including the fallback evidence. A failed
			// transaction cannot leave either user totals or an extra debit behind.
			reject := "RAISE(ABORT, 'test rejection')"
			if tc.silent {
				reject = "RAISE(IGNORE)"
			}
			require.NoError(t, model.DB.Exec("CREATE TRIGGER reject_funded_log BEFORE INSERT ON logs WHEN NEW.model_name='atomic-test' BEGIN SELECT "+reject+"; END").Error)
			t.Cleanup(func() { require.NoError(t, model.DB.Exec("DROP TRIGGER reject_funded_log").Error) })
			params := model.RecordConsumeLogParams{ModelName: "atomic-test", ChannelId: info.ChannelId, TokenId: info.TokenId, Quota: tc.actual, Other: model.NewLogOther()}
			recordSynchronousUsage(ctx, info, true, params)
			info.Billing.Refund(ctx)
			recordSynchronousUsage(ctx, info, true, params)
			var user model.User
			require.NoError(t, model.DB.First(&user, info.UserId).Error)
			assert.Equal(t, 1000-tc.booked, user.Quota)
			assert.EqualValues(t, tc.booked, user.UsedQuota)
			assert.Equal(t, 1, user.RequestCount)
			token, err := model.GetTokenById(info.TokenId)
			require.NoError(t, err)
			assert.Equal(t, 1000-tc.booked, token.RemainQuota)
			var count int64
			require.NoError(t, model.DB.Model(&model.Log{}).Where("user_id=?", info.UserId).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

// Simulate losing the response after COMMIT has reached the database.
type lostConsumptionAckPool struct{ *sql.DB }

func (p lostConsumptionAckPool) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	tx, err := p.DB.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &lostConsumptionAck{tx}, nil
}

type lostConsumptionAck struct{ *sql.Tx }

func (tx *lostConsumptionAck) Commit() error {
	if err := tx.Tx.Commit(); err != nil {
		return err
	}
	return errors.New("lost acknowledgement")
}

func TestSynchronousCommitUnknownCannotReplayOrRefund(t *testing.T) {
	ctx, info := synchronousWalletFixture(t, 100)
	db := model.DB
	pool, err := db.DB()
	require.NoError(t, err)
	wrapped := db.WithContext(t.Context())
	wrapped.Statement.ConnPool = lostConsumptionAckPool{pool}
	model.DB, model.LOG_DB = wrapped, wrapped
	t.Cleanup(func() { model.DB, model.LOG_DB = db, db })
	params := model.RecordConsumeLogParams{ChannelId: info.ChannelId, TokenId: info.TokenId, Quota: 150, Other: model.NewLogOther()}
	recordSynchronousUsage(ctx, info, true, params)
	model.DB, model.LOG_DB = db, db
	recordSynchronousUsage(ctx, info, true, params)
	info.Billing.Refund(ctx)
	assert.False(t, info.Billing.NeedsRefund())
	var user model.User
	require.NoError(t, db.First(&user, info.UserId).Error)
	assert.EqualValues(t, 850, user.Quota)
	assert.EqualValues(t, 150, user.UsedQuota)
	var logs []model.Log
	require.NoError(t, db.Where("user_id=?", info.UserId).Find(&logs).Error)
	require.Len(t, logs, 1)
	assert.Equal(t, 150, logs[0].Quota)
}

func TestSubscriptionFullReturnClearsProvisionalConsumption(t *testing.T) {
	ctx, info := synchronousWalletFixture(t, 0)
	sub := model.UserSubscription{UserId: info.UserId, AmountUsed: 100, AmountTotal: 1000}
	require.NoError(t, model.DB.Create(&sub).Error)
	t.Cleanup(func() { require.NoError(t, model.DB.Delete(&sub).Error) })
	s := info.Billing.(*BillingSession)
	s.preConsumedQuota = 100
	s.funding = &SubscriptionFunding{userId: info.UserId, subscriptionId: sub.Id, preConsumed: 100, AmountTotal: 1000, AmountUsedAfter: 100}
	s.syncRelayInfo()
	info.IsPlayground = true
	other := model.NewLogOther()
	appendBillingInfo(info, other)
	recordSynchronousUsage(ctx, info, false, model.RecordConsumeLogParams{ChannelId: info.ChannelId, TokenId: info.TokenId, Other: other})
	require.NoError(t, model.DB.First(&sub, sub.Id).Error)
	assert.Zero(t, sub.AmountUsed)
	var log model.Log
	require.NoError(t, model.DB.Where("user_id=?", info.UserId).Take(&log).Error)
	assert.Zero(t, log.Quota)
	var values map[string]any
	require.NoError(t, common.UnmarshalJsonStr(log.Other, &values))
	assert.NotContains(t, values, "subscription_consumed")
	assert.EqualValues(t, -100, values["subscription_post_delta"])
	assert.EqualValues(t, 1000, values["subscription_remain"])
}

func TestSynchronousSubscriptionOverrunRecordsOnlyAppliedDelta(t *testing.T) {
	ctx, info := synchronousWalletFixture(t, 0)
	sub := model.UserSubscription{UserId: info.UserId, AmountTotal: 100, AmountUsed: 90}
	require.NoError(t, model.DB.Create(&sub).Error)
	t.Cleanup(func() { require.NoError(t, model.DB.Delete(&sub).Error) })
	session := info.Billing.(*BillingSession)
	session.funding = &SubscriptionFunding{userId: info.UserId, subscriptionId: sub.Id, AmountTotal: 100, AmountUsedAfter: 90}
	session.syncRelayInfo()
	params := model.RecordConsumeLogParams{ChannelId: info.ChannelId, TokenId: info.TokenId, Quota: 25, Other: model.NewLogOther()}
	recordSynchronousUsage(ctx, info, true, params)
	recordSynchronousUsage(ctx, info, true, params)
	require.NoError(t, model.DB.First(&sub, sub.Id).Error)
	assert.EqualValues(t, 100, sub.AmountUsed)
	assert.EqualValues(t, 10, info.SubscriptionPostDelta)
	assert.Equal(t, 975, getTokenRemainQuota(t, info.TokenId))
	var logs []model.Log
	require.NoError(t, model.DB.Where("user_id = ?", info.UserId).Find(&logs).Error)
	require.Len(t, logs, 1)
	assert.Equal(t, 25, logs[0].Quota)
	var values map[string]any
	require.NoError(t, common.UnmarshalJsonStr(logs[0].Other, &values))
	assert.EqualValues(t, 10, values["subscription_post_delta"])
	assert.EqualValues(t, 10, values["subscription_consumed"])
	assert.EqualValues(t, 0, values["subscription_remain"])
}
