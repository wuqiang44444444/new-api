package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/modelarkusage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConsumptionModelArkReportedZero(t *testing.T) {
	ctx, db, reader, worker, s := consumptionReaderFixture(t, "sqlite")
	task := Task{
		ID: 1, TaskID: "video-1", UserId: 7, AppID: 3, ChannelId: 4,
		Status: TaskStatusSuccess, FinishTime: s.day + 10, BillingState: TaskBillingStateSettled, Quota: 80,
		PrivateData: TaskPrivateData{ModelArkUsage: &modelarkusage.Display{PromptTokens: common.GetPointer(0)}},
	}
	require.NoError(t, db.Create(&task).Error)
	now := s.day + 100000
	require.NoError(t, worker.build(ctx, s.day, now, readConsumptionPage))

	var detail consumptionDetail
	require.NoError(t, db.Where("day = ?", s.day).Take(&detail).Error)
	assert.Equal(t, common.GetPointer[int64](0), detail.Upstream.Input)
	assert.Nil(t, detail.Upstream.TaskTokens)
	assert.Nil(t, detail.Usage.PromptTokens)
	assert.Nil(t, detail.Customer.Input)
	assert.Nil(t, detail.Customer.TaskTokens)
	assert.Equal(t, testQuota(80), detail.FinalQuota)

	filter := ConsumptionFilter{View: "upstream", Group: "day", Start: s.day, End: s.day + 86400}
	selection, err := reader.Select(ctx, 9, filter, now)
	require.NoError(t, err)
	page, _, err := reader.Read(ctx, 9, selection, ConsumptionCursor{}, 5, &ConsumptionNames{})
	require.NoError(t, err)
	require.Len(t, page.Rows, 1)
	require.NotNil(t, page.Rows[0].Upstream)
	usage := page.Rows[0].Upstream.Usage
	assert.EqualValues(t, 1, usage.Calls)
	assert.Zero(t, usage.MissingUsage)
	assert.Equal(t, "0", usage.Values["input"].String())
}

func TestConsumptionModelArkInputIndependentOfSettlement(t *testing.T) {
	for _, tc := range []struct {
		name, usage string
		want        *int64
	}{
		{"reported", `{"prompt_tokens":42,"total_seconds":"old"}`, common.GetPointer[int64](42)},
		{"missing", `{"total_seconds":12,"web_search":2}`, nil},
		{"null", `{"prompt_tokens":null}`, nil},
		{"invalid", `{"prompt_tokens":"42"}`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := consumptionTaskRow{
				ID: 1, UserId: 7, AppID: 3, FinishTime: 1798646400, Status: TaskStatusSuccess,
				BillingState: TaskBillingStateSettled, Quota: 50,
				PrivateData: []byte(`{"async_billing":{"actual_usage_reported":true,"actual_tokens":88,
					"calculation_source":"settlement","calculation":{"billing_unit":"token"}},"modelark_usage":` + tc.usage + `}`),
			}
			task := row.task()
			fact, err := consumptionFromTask(&task, nil)
			require.NoError(t, err)
			require.NotNil(t, fact)
			assert.Equal(t, tc.want, fact.Line.Upstream.Input)
			assert.Nil(t, fact.Line.Usage.PromptTokens)
			assert.Nil(t, fact.Line.Customer.Input)
			assert.Equal(t, common.GetPointer[int64](88), fact.Line.Upstream.TaskTokens)
			assert.Equal(t, common.GetPointer[int64](88), fact.Line.Customer.TaskTokens)
			assert.Equal(t, testQuota(50), fact.Line.FinalQuota)
		})
	}
}
