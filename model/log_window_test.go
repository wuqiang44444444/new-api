package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLogWindowPaginationAcrossLateMonthBoundary(t *testing.T) {
	db, _, _ := setupBillingReportTest(t)
	ctx := t.Context()
	edge := time.Date(2026, 12, 1, 0, 0, 0, 0, UsageAnalyticsZone()).Unix()
	// A previous month's last-second write can have a higher ID than the
	// following month. Another, unrelated date must not widen this snapshot.
	require.NoError(t, db.Create(&[]Log{
		{Id: 10, CreatedAt: edge, UserId: 7, RequestId: "dec-first"},
		{Id: 20, CreatedAt: edge + 1, UserId: 7, RequestId: "dec-last"},
		{Id: 30, CreatedAt: edge - 1, UserId: 7, RequestId: "nov-late"},
		{Id: 50, CreatedAt: edge + 2, UserId: 7, RequestId: "outside"},
	}).Error)
	filter := LogFilter{StartTimestamp: edge - 1, EndTimestamp: edge + 1}
	page, err := GetUsageLogPage(ctx, 7, filter, "start", 1, 1, 0, common.RoleCommonUser, UsageLogTotalDeferred)
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	assert.Equal(t, "nov-late", page.Items[0].RequestId)
	// This backfill has a lower ID than the global maximum but was not visible
	// when this range was pinned.
	require.NoError(t, db.Create(&Log{Id: 40, CreatedAt: edge, UserId: 7, RequestId: "after"}).Error)
	second, err := GetUsageLogPage(ctx, 7, filter, page.PageSnapshot, 2, 1, 0, common.RoleCommonUser, UsageLogTotalDeferred)
	require.NoError(t, err)
	require.Len(t, second.Items, 1)
	assert.Equal(t, "dec-last", second.Items[0].RequestId)
	counted, err := GetUsageLogPage(ctx, 7, filter, page.PageSnapshot, 1, 1, 0, common.RoleCommonUser, UsageLogTotalOnly)
	require.NoError(t, err)
	assert.EqualValues(t, 3, counted.Total)
	fresh, err := GetNumberedUsageLogPage(ctx, 7, filter, "start", 1, 10, 0, common.RoleCommonUser)
	require.NoError(t, err)
	require.Len(t, fresh.Items, 4)
	assert.Equal(t, "after", fresh.Items[0].RequestId)
	filter.StartTimestamp, filter.EndTimestamp = edge-2, edge-2
	empty, err := GetNumberedUsageLogPage(ctx, 7, filter, "start", 1, 10, 0, common.RoleCommonUser)
	require.NoError(t, err)
	assert.Empty(t, empty.Items)
	assert.Zero(t, empty.Total)
}
