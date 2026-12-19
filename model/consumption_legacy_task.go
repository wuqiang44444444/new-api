package model

import (
	"context"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
)

type consumptionLegacyCharge struct {
	quota *int64
}

// The adjustment request ID identifies the task row even when public task
// references repeat. A hold, a refund or a similar timestamp is not a key.
func consumptionTaskAdjustments(ctx context.Context, day int64, tasks []consumptionTask) (map[int64]*consumptionLegacyCharge, map[int64]string, error) {
	byRequest := map[string]*consumptionTask{}
	var keys []string

	for i := range tasks {
		t := &tasks[i]
		if t.ID <= 0 || t.FinishTime <= 0 || t.Platform == constant.TaskPlatformAzureBatch {
			continue
		}

		if t.BillingState != "" {
			data := &t.PrivateData
			a := data.AsyncBilling
			if t.BillingState != TaskBillingStateSettled || data.VideoUpstreamProtocol == "" || data.ImageTask != nil || a == nil || !a.ActualUsageReported || (data.BillingContext != nil && data.BillingContext.PerCallBilling) {
				continue
			}
			if t.settlement.invalidUnit || t.settlement.unit != "" {
				continue
			}
		}
		key := fmt.Sprintf("%s%d:adjustment", taskBillingDeliveryRequestPrefix, t.ID)
		keys = append(keys, key)
		byRequest[key] = t
	}
	if len(keys) == 0 {
		return nil, nil, nil
	}
	end := day + billingReportDaySeconds
	scope := archiveLogScope{taskEvents: keys}
	src, closeRead, err := archiveReadDB(context.WithValue(ctx, archiveLogScopeKey{}, scope), usageReportLogDB(ctx), day, end-1, 0)
	if err != nil {
		return nil, nil, err
	}
	defer closeRead()
	var logs []Log
	if err := src.Select("request_id,user_id,token_id,other").Where("request_id IN ? AND created_at>=? AND created_at<?", keys, day, end).Find(&logs).Error; err != nil {
		return nil, nil, err
	}
	charges := map[int64]*consumptionLegacyCharge{}
	modes := map[int64]string{}
	for _, l := range logs {
		t := byRequest[l.RequestId]
		if t == nil || l.UserId != t.UserId || l.TokenId != t.PrivateData.TokenId {
			continue
		}
		if t.BillingState != "" {
			if _, seen := modes[t.ID]; seen {
				modes[t.ID] = ""
				continue
			}
			modes[t.ID] = ""
			var event struct {
				Event string `json:"task_billing_event"`
				Admin struct {
					Snapshot struct {
						Mode string `json:"billing_mode"`
					} `json:"statement_snapshot"`
				} `json:"admin_info"`
			}
			if common.UnmarshalJsonStr(l.Other, &event) == nil && event.Event == "adjustment" && ValidBillingReconciliationMode(event.Admin.Snapshot.Mode) {
				modes[t.ID] = event.Admin.Snapshot.Mode
			}
			continue
		}
		if _, seen := charges[t.ID]; seen {
			charges[t.ID] = nil
			continue
		}
		charges[t.ID] = nil
		var event struct {
			Kind  string `json:"task_billing_event"`
			Quota *int64 `json:"actual_quota"`
		}
		if common.UnmarshalJsonStr(l.Other, &event) == nil && (event.Kind == "" || event.Kind == "adjustment") && event.Quota != nil {
			charges[t.ID] = &consumptionLegacyCharge{quota: event.Quota}
		}
	}
	return charges, modes, nil
}
