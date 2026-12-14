package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUsageRetirementSkipsMailAndStageWithoutBlockingNextGeneration(t *testing.T) {
	db, start, _ := setupBillingReportTest(t)
	require.NoError(t, db.AutoMigrate(&Option{}, &CustomerExportJob{}, &ResourceAlertEpisode{}, &ResourceAlertDelivery{}))
	t.Setenv("PERSONAL_USAGE_REPORT_MAIL_ENABLED", "true")
	ctx := t.Context()
	now := common.GetTimestamp()
	require.NoError(t, db.Create(&[]usageReportDayRow{
		{Generation: "stage", UserID: -1, CreatedAt: now - 2*86400},
		{Generation: "mail", UserID: -1, Payload: "{}", CreatedAt: now - 120, RetiredAt: now},
		{Generation: "free", UserID: -1, Payload: "{}", CreatedAt: now - 60, RetiredAt: now},
		{Generation: "free", UserID: 7, Payload: "{}", CreatedAt: now - 60},
	}).Error)
	require.NoError(t, db.Create(&dailyReportStage{Start: start, Kind: DailyReportUsage, Generation: "stage", AsOf: now - 2*86400}).Error)
	require.NoError(t, db.Create(&usageReportRank{Generation: "free"}).Error)
	episode := ResourceAlertEpisode{Resource: PersonalUsageReportMail, OpenedAt: start, UsageReportGeneration: "mail"}
	recipients := []string{"fixture@example.invalid"}
	opened, err := OpenResourceAlert(ctx, episode, recipients)
	require.NoError(t, err)
	require.True(t, opened)
	var delivery ResourceAlertDelivery
	require.NoError(t, db.First(&delivery).Error)
	for _, status := range []string{MailDeliveryPending, MailDeliveryRetryWait, MailDeliverySending} {
		require.NoError(t, db.Model(&delivery).Update("status", status).Error)
		_, err := PruneUsageReportRows(ctx, now)
		require.NoError(t, err)
		var marker usageReportDayRow
		require.NoError(t, db.Where("generation = ?", "mail").Take(&marker).Error)
		assert.Zero(t, marker.UnavailableAt)
	}
	for range 3 {
		removed, err := PruneUsageReportRows(ctx, now+60)
		require.NoError(t, err)
		require.True(t, removed)
	}
	var count int64
	for _, table := range []any{&usageReportDayRow{}, &usageReportRank{}} {
		require.NoError(t, db.Model(table).Where("generation = ?", "free").Count(&count).Error)
		assert.Zero(t, count)
	}
	require.NoError(t, db.Model(&usageReportDayRow{}).Where("generation = ?", "stage").Count(&count).Error)
	assert.EqualValues(t, 1, count)
	require.NoError(t, db.Model(&delivery).Update("status", MailDeliveryAccepted).Error)
	_, err = PruneUsageReportRows(ctx, now+61)
	require.NoError(t, err)
	opened, err = OpenResourceAlert(ctx, episode, recipients)
	require.NoError(t, err)
	assert.False(t, opened, "no new mail may reference a closed version")
	removed, err := PruneUsageReportRows(ctx, now+121)
	require.NoError(t, err)
	assert.True(t, removed)
	require.NoError(t, db.Model(&usageReportDayRow{}).Where("generation = ?", "mail").Count(&count).Error)
	assert.Zero(t, count)
}
