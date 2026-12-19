package model

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
)

// The adjustment request ID identifies the task row even when public task
// references repeat. A hold, a refund or a similar timestamp is not a key.
func legacyConsumptionCharges(ctx context.Context, day int64, tasks []Task) (map[int64]*int64, error) {
	byRequest := map[string]*Task{}
	var keys []string

	for i := range tasks {
		t := &tasks[i]
		if t.BillingState != "" || t.ID <= 0 || t.FinishTime <= 0 || t.Platform == constant.TaskPlatformAzureBatch {
			continue
		}

		key := fmt.Sprintf("%s%d:adjustment", taskBillingDeliveryRequestPrefix, t.ID)
		keys = append(keys, key)
		byRequest[key] = t
	}
	if len(keys) == 0 {
		return nil, nil
	}
	end := day + billingReportDaySeconds
	scope := archiveLogScope{taskEvents: keys}
	src, closeRead, err := archiveReadDB(context.WithValue(ctx, archiveLogScopeKey{}, scope), usageReportLogDB(ctx), day, end-1, 0)
	if err != nil {
		return nil, err
	}
	defer closeRead()
	var logs []Log
	if err := src.Select("request_id,user_id,token_id,other").Where("request_id IN ? AND created_at>=? AND created_at<?", keys, day, end).Find(&logs).Error; err != nil {
		return nil, err
	}
	charges := map[int64]*int64{}
	for _, l := range logs {
		t := byRequest[l.RequestId]
		if t == nil || l.UserId != t.UserId || l.TokenId != t.PrivateData.TokenId {
			continue
		}
		var other map[string]json.RawMessage
		if common.UnmarshalJsonStr(l.Other, &other) == nil {
			charges[t.ID] = consumptionValue[int64](other["actual_quota"])
		}
	}
	return charges, nil
}
