package model

import (
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConsumptionLegacyCharges(t *testing.T) {
	ctx, db, w, s := consumptionDayFixture(t, "parallel")
	var tasks []Task
	var logs []Log
	for i := 1; i <= 4; i++ {
		ref := fmt.Sprintf("old-%d", i)
		charge, held := 160000, 160000
		if i == 4 {
			charge, held = 200000, 146000
		}
		task := Task{ID: int64(i), TaskID: ref, UserId: 7, AppID: 3, ChannelId: 2, Status: TaskStatusSuccess, SubmitTime: s.day + 2, FinishTime: s.day + 50, Quota: charge, Properties: Properties{OriginModelName: "video"}, PrivateData: TaskPrivateData{TokenId: 3, BillingContext: &TaskBillingContext{PerCallBilling: true, ModelPrice: 0.32}}}
		tasks = append(tasks, task)
		log := Log{Id: i, Type: LogTypeConsume, UserId: 7, TokenId: 3, ChannelId: 2, ModelName: "video", RequestId: ref, CreatedAt: task.SubmitTime, Quota: held, Other: fmt.Sprintf(`{"task_id":"%s","task_billing_event":"create"}`, ref)}
		logs = append(logs, log)
		if i == 4 {
			log.Id, log.CreatedAt, log.Quota, log.RequestId = 5, task.FinishTime, 54000, "task-billing:4:adjustment"
			log.Other = `{"task_id":"old-4","task_billing_event":"adjustment","pre_consumed_quota":146000,"actual_quota":200000,"admin_info":{"statement_snapshot":{"actual_quota":1}}}`
			logs = append(logs, log)
		}
	}
	require.NoError(t, db.Create(&tasks).Error)
	require.NoError(t, db.Create(&logs).Error)
	p, err := readConsumptionPage(ctx, consumptionDay{Day: s.day, Source: consumptionTasks}, 10)
	require.NoError(t, err)
	require.Len(t, p.Rows, 4)
	publishConsumptionDay(t, ctx, w, s, p.Rows...)
	var group consumptionDaily
	require.NoError(t, db.Take(&group).Error)
	assert.Equal(t, common.GetPointer(int64(200000)), group.FinalQuota)
	assert.EqualValues(t, 4, group.Customer.Calls)
	assert.EqualValues(t, 3, group.MissingAmount)
	var kept []Log
	require.NoError(t, db.Order("id").Find(&kept).Error)
	assert.Equal(t, logs, kept)

	// Public task references, equal amounts and timestamps do not identify settlement.
	tasks[3].Quota = 146000
	tasks[3].AppID = 42
	logs[4].Id = 6
	logs[4].RequestId = "task-billing:4:customer_refund"
	logs[4].Other = `{"actual_quota":0}`
	require.NoError(t, db.Create(&logs[4]).Error)
	charges, err := legacyConsumptionCharges(ctx, s.day, tasks)
	require.NoError(t, err)
	assert.Equal(t, map[int64]*int64{4: common.GetPointer(int64(200000))}, charges)
	tasks[3].PrivateData.TokenId = 9
	charges, err = legacyConsumptionCharges(ctx, s.day, tasks)
	require.NoError(t, err)
	assert.Empty(t, charges)
}
