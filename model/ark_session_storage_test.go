package model

import (
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestArkSessionStorageRoundsExactHalfQuota(t *testing.T) {
	for _, tt := range []struct {
		expression string
		want       int
	}{
		{`tier("storage", u("storage_token_hours") * 0.29 / 1000000)`, 15},
		{`tier("storage", u("storage_token_hours") / 1000000 * 0.29)`, 15},
		{`tier("storage", u("storage_token_hours") * 0.28999999999999999 / 1000000)`, 14},
	} {
		_, tier, err := billingexpr.StorageHourlyPrice(tt.expression, nil)
		require.NoError(t, err)
		row := ArkPrefixCache{MeterVersion: setting.ArkSessionPlatformStorageMeter, StorageExpr: tt.expression,
			StorageTier: tier, QuotaPerUnit: "500000", MaxStored: 100}
		quota, err := row.storageQuota(100, false)
		require.NoError(t, err)
		assert.Equal(t, tt.want, quota, tt.expression)
		hold, err := row.storageQuota(100, true)
		require.NoError(t, err)
		assert.Equal(t, 15, hold)
	}
}

func TestArkSessionLocalStorageReservesAndSettlesClosedHours(t *testing.T) {
	previousAllowed := arkSessionLocalBillingAllowed
	arkSessionLocalBillingAllowed = func() bool { return true }
	t.Cleanup(func() { arkSessionLocalBillingAllowed = previousAllowed })
	for _, test := range []struct {
		name          string
		unknownDelete bool
		charged       int
		released      int
		hours         int
		outcome       string
	}{
		{name: "two closed hours", charged: 68, hours: 2, outcome: "metered"},
		{name: "unconfirmed delete stops the affected hour", unknownDelete: true, charged: 34, released: 34, hours: 1, outcome: "deadline"},
	} {
		t.Run(test.name, func(t *testing.T) {
			arkCacheTestDB(t, true)
			previousQuotaPerUnit := common.QuotaPerUnit
			common.QuotaPerUnit = 500000
			t.Cleanup(func() { common.QuotaPerUnit = previousQuotaPerUnit })
			ctx := t.Context()
			user := User{Username: "storage-pilot", Quota: 1000}
			require.NoError(t, DB.Create(&user).Error)
			token := Token{UserId: user.Id, Key: "storage-test-key", RemainQuota: 1000}
			require.NoError(t, DB.Create(&token).Error)
			channel := Channel{Name: "storage-pilot"}
			require.NoError(t, DB.Create(&channel).Error)
			const hour int64 = 1756656000
			round := ArkPrefixCache{
				ID: ArkSessionCacheIDPrefix + "local", KeyDigest: ArkSessionCacheKeyDigest("local"),
				UserID: user.Id, TokenID: token.Id, ChannelID: channel.Id, Model: "seed",
				State: ArkCacheSending, SessionRound: 1, SentAt: hour + 3540, ExpiresAt: hour + 3660,
				InferenceHeldQuota: 100, MeterVersion: ArkSessionLocalMeterVersion,
			}
			require.NoError(t, round.ReserveArkSessionLocalStorage("1", 100))
			_, err := ClaimArkPrefixCache(ctx, &round, 8, 10, 100, arkCacheTestClock(round.SentAt))
			require.NoError(t, err)
			require.NoError(t, DB.First(&user, user.Id).Error)
			assert.Equal(t, 800, user.Quota)

			round.State, round.ProviderID, round.CreatedAt = ArkCacheInferencePending, "resp_example", round.SentAt
			round.InputTokens, round.ReadTokens, round.OutputTokens = 100, 40, 8
			round.InferenceQuota, round.InferenceLog = 37, `{"billing_source":"wallet"}`
			require.NoError(t, CompleteArkPrefixCache(ctx, round))
			require.NoError(t, SettleArkPrefixCache(ctx, round.ID, round.FundsDeadline+1))
			pending, err := FindArkPrefixCache(ctx, user.Id, token.Id, round.ID)
			require.NoError(t, err)
			assert.Equal(t, 100, pending.HeldQuota)
			assert.Zero(t, pending.FundsClosedAt)
			require.NoError(t, SettleArkSessionInference(ctx, round.ID, common.GetTimestamp()))
			saved, err := FindArkPrefixCache(ctx, user.Id, token.Id, round.ID)
			require.NoError(t, err)
			assert.Equal(t, 68, saved.HeldQuota)
			require.NoError(t, DB.First(&user, user.Id).Error)
			assert.Equal(t, 895, user.Quota)

			require.NoError(t, SettleArkPrefixCache(ctx, round.ID, hour+3599))
			var evidence []ArkPrefixCacheHour
			require.NoError(t, DB.Find(&evidence).Error)
			require.Empty(t, evidence)
			require.ErrorIs(t, RecordArkPrefixCacheHour(ctx, ArkPrefixCacheHour{
				CacheID: round.ID, HourStart: hour, Tokens: 68,
			}, hour+3600), ErrArkCacheConflict)
			require.NoError(t, SettleArkPrefixCache(ctx, round.ID, hour+3600))
			require.NoError(t, SettleArkPrefixCache(ctx, round.ID, hour+3600))
			require.NoError(t, DB.Find(&evidence).Error)
			require.Len(t, evidence, 1)
			assert.Equal(t, 68, evidence[0].Tokens)
			assert.Equal(t, 34, evidence[0].Quota)
			require.NoError(t, DeliverArkPrefixCacheLog(ctx, evidence[0].ID, hour+3600))
			require.NoError(t, DeliverArkSessionLog(ctx, round.ID))
			require.NoError(t, DB.First(&evidence[0], evidence[0].ID).Error)
			assert.Positive(t, evidence[0].DeliveredAt)
			if test.unknownDelete {
				require.NoError(t, BeginArkPrefixCacheDelete(ctx, saved, hour+3610))
				require.NoError(t, ObserveArkCacheAbsent(ctx, round.ID, hour+3620))
			}
			require.NoError(t, SettleArkPrefixCache(ctx, round.ID, hour+7200))
			require.NoError(t, SettleArkPrefixCache(ctx, round.ID, round.FundsDeadline))
			require.NoError(t, SettleArkPrefixCache(ctx, round.ID, round.FundsDeadline+60))
			saved, err = FindArkPrefixCache(ctx, user.Id, token.Id, round.ID)
			require.NoError(t, err)
			assert.Equal(t, test.charged, saved.SettledQuota)
			assert.Equal(t, test.released, saved.ReleasedQuota)
			assert.Equal(t, test.outcome, saved.FundsOutcome)
			assert.Zero(t, saved.HeldQuota)
			require.NoError(t, DB.Order("hour_start").Find(&evidence).Error)
			require.Len(t, evidence, test.hours)
			for i, event := range evidence {
				assert.Equal(t, hour+3600*int64(i), event.HourStart)
				assert.Equal(t, 68, event.Tokens)
				assert.Zero(t, event.OperatorID)
			}
			require.NoError(t, DB.First(&user, user.Id).Error)
			require.NoError(t, DB.First(&token, token.Id).Error)
			assert.Equal(t, 1000-37-test.charged, user.Quota)
			assert.Equal(t, user.Quota, token.RemainQuota)
			assert.EqualValues(t, 1, user.RequestCount)
		})
	}
}

func TestArkSessionStorageFreezesPublishedExpressionPerWrite(t *testing.T) {
	arkCacheTestDB(t, false)
	require.NoError(t, DB.AutoMigrate(&Option{}))
	old := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = old })
	ctx := t.Context()
	user := User{Username: "storage-expression", Quota: 1000}
	require.NoError(t, DB.Create(&user).Error)
	key := Token{UserId: user.Id, Key: "storage-expression-key", RemainQuota: 1000}
	require.NoError(t, DB.Create(&key).Error)
	channel := Channel{Name: "storage-expression"}
	require.NoError(t, DB.Create(&channel).Error)
	const hour int64 = 1756656000
	const name = "seed-lite"
	published := Option{Key: ModelStorageHourlyExprOption}
	expressions := []string{
		`tier("v1", u("storage_token_hours") / 1000000)`,
		`tier("v2", u("storage_token_hours") * 2 / 1000000)`,
	}
	rounds := make([]ArkPrefixCache, 0, len(expressions))
	for _, expr := range expressions {
		value, err := common.Marshal(map[string]string{name: expr})
		require.NoError(t, err)
		published.Value = string(value)
		require.NoError(t, DB.Save(&published).Error)
		active, err := GetModelStorageHourlyExpr(ctx, name)
		require.NoError(t, err)
		row := ArkPrefixCache{ID: ArkSessionCacheIDPrefix + common.GetUUID(), KeyDigest: ArkSessionCacheKeyDigest(expr),
			UserID: user.Id, TokenID: key.Id, ChannelID: channel.Id, Model: name,
			State: ArkCacheSending, SessionRound: 1, ExpiresAt: hour + 300, SentAt: hour + 10,
			MeterVersion: setting.ArkSessionPlatformStorageMeter}
		require.NoError(t, row.ReserveArkSessionStorage(active, 100))
		_, err = ClaimArkPrefixCache(ctx, &row, 8, 8, 500, arkCacheTestClock(row.SentAt))
		require.NoError(t, err)
		row.State, row.CreatedAt, row.ProviderID = ArkCacheInferencePending, hour+10, "resp_example"
		row.InputTokens, row.ReadTokens, row.OutputTokens = 60, 30, 10
		row.InferenceLog = `{"billing_source":"wallet"}`
		require.NoError(t, CompleteArkPrefixCache(ctx, row))
		require.NoError(t, SettleArkSessionInference(ctx, row.ID, common.GetTimestamp()))
		rounds = append(rounds, row)
	}
	require.NoError(t, DB.Delete(&published).Error)
	for i, row := range rounds {
		require.NoError(t, SettleArkPrefixCache(ctx, row.ID, hour+3600))
		require.NoError(t, SettleArkPrefixCache(ctx, row.ID, hour+3660))
		var event ArkPrefixCacheHour
		require.NoError(t, DB.Take(&event, "cache_id = ?", row.ID).Error)
		assert.Equal(t, 40, event.Tokens)
		assert.Equal(t, 20*(i+1), event.Quota)
		require.NoError(t, DeliverArkPrefixCacheLog(ctx, event.ID, hour+3660))
	}
	require.NoError(t, DB.First(&user, user.Id).Error)
	require.NoError(t, DB.First(&key, key.Id).Error)
	assert.Equal(t, 940, user.Quota)
	assert.Equal(t, 940, key.RemainQuota)
	var events []Log
	require.NoError(t, LOG_DB.Where("user_id=?", user.Id).Find(&events).Error)
	require.Len(t, events, 2)
	assert.Equal(t, 60, events[0].Quota+events[1].Quota)
	for _, event := range events {
		assert.Zero(t, event.PromptTokens+event.CompletionTokens)
		assert.Zero(t, billingStatementRequestCount(parseBillingReconciliationLog(upstreamBillingLogFact(event, event.Group))))
	}
}

func TestArkSessionStorageFreezesSystemExchangeRate(t *testing.T) {
	arkCacheTestDB(t, false)
	prior := operation_setting.USDExchangeRate
	previousQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() {
		common.QuotaPerUnit = previousQuotaPerUnit
		require.NoError(t, operation_setting.SetUSDExchangeRate(strconv.FormatFloat(prior, 'g', -1, 64)))
	})
	const expression = `tier("storage_hourly", u("storage_token_hours") * 0.017 / usd_exchange_rate() / 1000000)`
	const hour int64 = 1756656000
	require.NoError(t, operation_setting.SetUSDExchangeRate("5"))
	require.NoError(t, validateModelStorageHourlyPrice(expression))
	first := ArkPrefixCache{ID: "first", MeterVersion: setting.ArkSessionPlatformStorageMeter, ExpiresAt: hour + 300}
	require.NoError(t, first.ReserveArkSessionStorage(expression, 10000))
	require.NoError(t, DB.Create(&first).Error)

	require.NoError(t, operation_setting.SetUSDExchangeRate("10"))
	second := ArkPrefixCache{MeterVersion: setting.ArkSessionPlatformStorageMeter, ExpiresAt: first.ExpiresAt}
	require.NoError(t, second.ReserveArkSessionStorage(expression, 10000))
	require.NoError(t, DB.Take(&first, "id = ?", first.ID).Error)
	assert.Equal(t, "0.0034", first.PricePerMTokHr)
	assert.Equal(t, "0.0017", second.PricePerMTokHr)
	assert.Equal(t, 2*second.HeldQuota, first.HeldQuota)

	require.Error(t, operation_setting.SetUSDExchangeRate("0"))
	require.ErrorContains(t, validateModelStorageHourlyPrice(expression), "USDExchangeRate")
	assert.Error(t, (&ArkPrefixCache{}).ReserveArkSessionStorage(expression, 10000))
	require.NoError(t, validateModelStorageHourlyPrice(`tier("usd", u("storage_token_hours") * 0.0025 / 1000000)`))
	for _, sample := range []struct {
		row  ArkPrefixCache
		want int
	}{
		{first, 17},
		{second, 9},
	} {
		quota, err := sample.row.storageQuota(10000, false)
		require.NoError(t, err)
		assert.Equal(t, sample.want, quota)
	}
}

func TestArkSessionLocalStorageDeleteUsesBillableIntersection(t *testing.T) {
	previousAllowed := arkSessionLocalBillingAllowed
	arkSessionLocalBillingAllowed = func() bool { return true }
	t.Cleanup(func() { arkSessionLocalBillingAllowed = previousAllowed })
	const hour int64 = 1756656000
	for _, test := range []struct {
		name               string
		state              string
		created, expiry    int64
		requested, deleted int64
		wantHours          int64
	}{
		{name: "same second", state: ArkCacheDeleted, created: hour + 10, expiry: hour + 90, deleted: hour + 10},
		{name: "exact next hour", state: ArkCacheDeleted, created: hour + 3590, expiry: hour + 3630, deleted: hour + 3600, wantHours: 1},
		{name: "absent after expiry", state: ArkCacheAbsent, created: hour + 10, expiry: hour + 60, requested: hour + 90, wantHours: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			arkCacheTestDB(t, false)
			user := User{Username: "storage-delete", Quota: 90}
			require.NoError(t, DB.Create(&user).Error)
			round := ArkPrefixCache{ID: ArkSessionCacheIDPrefix + "delete", UserID: user.Id, SessionRound: 1,
				MeterVersion: ArkSessionLocalMeterVersion, PricePerMTokHr: "1", QuotaPerUnit: "500000",
				State: test.state, CreatedAt: test.created, ExpiresAt: test.expiry, DeleteRequestedAt: test.requested, DeletedAt: test.deleted,
				InputTokens: 20, InferenceSettledAt: test.created, HeldQuota: 10,
				NextHour: hour, NextActionAt: hour + 3600, FundsDeadline: hour + 10800}
			require.NoError(t, DB.Create(&round).Error)
			require.NoError(t, SettleArkPrefixCache(t.Context(), round.ID, hour+7200))
			var count int64
			require.NoError(t, DB.Model(&ArkPrefixCacheHour{}).Count(&count).Error)
			assert.Equal(t, test.wantHours, count)
			require.NoError(t, DB.First(&user, user.Id).Error)
			assert.Equal(t, 100-int(test.wantHours)*10, user.Quota)
		})
	}
}

func TestArkSessionLocalStorageIgnoresRestoredTestRowsOutsideIsolation(t *testing.T) {
	previousAllowed := arkSessionLocalBillingAllowed
	arkSessionLocalBillingAllowed = func() bool { return false }
	t.Cleanup(func() { arkSessionLocalBillingAllowed = previousAllowed })
	arkCacheTestDB(t, true)
	ctx := t.Context()
	const hour int64 = 1756656000
	row := ArkPrefixCache{ID: ArkSessionCacheIDPrefix + "restored", MeterVersion: ArkSessionLocalMeterVersion,
		State: ArkCacheInferencePending, SessionRound: 1, UserID: 1, CreatedAt: hour + 10, ExpiresAt: hour + 60,
		NextHour: hour, NextActionAt: hour + 3600, InferenceNextAt: hour + 3600, HeldQuota: 10,
		InferenceHeldQuota: 20, InferenceLogDueAt: hour + 3600}
	require.NoError(t, DB.Create(&row).Error)
	event := ArkPrefixCacheHour{CacheID: row.ID, HourStart: hour, SettledAt: hour + 3600}
	require.NoError(t, DB.Create(&event).Error)
	now := hour + 7200
	storage, err := ArkPrefixCacheDue(ctx, now)
	require.NoError(t, err)
	assert.Empty(t, storage)
	inference, err := ArkSessionInferenceDue(ctx, now)
	require.NoError(t, err)
	assert.Empty(t, inference)
	logs, err := ArkPrefixCacheLogsDue(ctx, now)
	require.NoError(t, err)
	assert.Empty(t, logs)
	require.NoError(t, SettleArkPrefixCache(ctx, row.ID, now))
	require.NoError(t, SettleArkSessionInference(ctx, row.ID, now))
	require.NoError(t, DeliverArkPrefixCacheLog(ctx, event.ID, now))
	require.NoError(t, DeliverArkSessionLog(ctx, row.ID))
	assert.False(t, ArkCacheOutstanding(ctx))
	require.NoError(t, DB.First(&row, "id = ?", row.ID).Error)
	assert.Equal(t, 10, row.HeldQuota)
	assert.Equal(t, 20, row.InferenceHeldQuota)
	assert.Zero(t, row.FundsClosedAt)
	var count int64
	require.NoError(t, LOG_DB.Model(&Log{}).Count(&count).Error)
	assert.Zero(t, count)
}
