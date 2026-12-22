package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConsumptionCustomerNamesOnAdminRank(t *testing.T) {
	ctx, db, reader, worker, day := consumptionReaderFixture(t, "parallel")
	require.NoError(t, db.Model(&User{}).Where("id = ?", 7).Update("display_name", "墨川工作室").Error)
	_, first := consumptionTestLog(t, day.day, 1, 90)
	_, second := consumptionTestLog(t, day.day, 2, 40)
	second.Line.Group.UserID, second.CustomerName = 8, "Previous username"
	_, third := consumptionTestLog(t, day.day, 3, 20)
	third.Line.Group.UserID, third.CustomerName = 10, "Historical customer"
	_, fourth := consumptionTestLog(t, day.day, 4, 10)
	fourth.Line.Group.UserID = 11
	_, fifth := consumptionTestLog(t, day.day, 5, 10)
	first.CustomerName, fifth.CustomerName = "First username", "Second username"
	publishConsumptionDay(t, ctx, worker, day, first, second, third, fourth, fifth)

	filter := ConsumptionFilter{View: "admin", Start: day.day, End: day.day + 86400, Group: "rank"}
	selection, err := reader.Select(ctx, 9, filter, filter.End+dailyReportCloseDelay)
	require.NoError(t, err)

	var cursor ConsumptionCursor
	for _, tc := range []struct {
		id    int
		quota int64
		name  string
	}{
		{7, 100, "墨川工作室"},
		{8, 40, "other"},
		{10, 20, "Historical customer"},
		{11, 10, ""},
	} {
		page, next, err := reader.WithCurrentCustomerNames().Read(ctx, 9, selection, cursor, 1, &ConsumptionNames{})
		require.NoError(t, err)
		require.Len(t, page.Rows, 1)
		assert.Equal(t, tc.id, page.Rows[0].UserID)
		assert.Equal(t, tc.name, page.Rows[0].Customer)
		require.NotNil(t, page.Rows[0].Charge)
		assert.Equal(t, testQuota(tc.quota), page.Rows[0].Charge.FinalQuota)
		cursor = next
	}

	historical, _, err := reader.Read(ctx, 9, selection, ConsumptionCursor{}, 25, &ConsumptionNames{})
	require.NoError(t, err)
	require.Len(t, historical.Rows, 4)
	assert.Empty(t, historical.Rows[0].Customer)
	assert.Equal(t, "Previous username", historical.Rows[1].Customer)
}
