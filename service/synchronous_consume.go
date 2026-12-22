package service

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

// Keep custom funding, separate log stores and Ark's key-adjustment evidence
// on their own settlement contracts.
func recordSynchronousUsage(ctx *gin.Context, info *relaycommon.RelayInfo, hasUsage bool, params model.RecordConsumeLogParams) {
	s, ok := info.Billing.(*BillingSession)
	if info.Billing == nil && common.LogConsumeEnabled && model.DB == model.LOG_DB && info.ArkAudioBilling == nil {
		// Legacy synchronous calls have no session but use the same funding sources.
		s = &BillingSession{relayInfo: info, preConsumedQuota: info.FinalPreConsumedQuota, funding: &WalletFunding{userId: info.UserId}}
		if info.BillingSource == BillingSourceSubscription {
			s.funding = &SubscriptionFunding{userId: info.UserId, subscriptionId: info.SubscriptionId}
		}
		info.Billing = s
		ok = true
	}
	if !ok || !common.LogConsumeEnabled || model.DB != model.LOG_DB || info.ArkAudioBilling != nil {
		var funded bool
		params.Quota, funded = settleSynchronousUsage(ctx, info, params.Quota, hasUsage)
		if !funded {
			params.Other.MarkFundingAdjustmentFailed()
		}
		if info.ArkAudioBilling != nil && info.ArkAudioBilling.UnappliedKeyDelta != nil {
			params.Other.SetAdmin("billing_key_adjustment_pending_quota", *info.ArkAudioBilling.UnappliedKeyDelta)
		}
		if info.BillingSource == BillingSourceSubscription {
			params.Other.ClearSubscriptionAmounts()
			appendBillingInfo(info, params.Other)
		}
		model.RecordConsumeLog(ctx, info.UserId, params)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.relayInfo != info {
		common.SysError("synchronous settlement session mismatch")
		return
	}
	if s.settled || s.refunded || s.fundingSettled {
		return
	}
	subID := 0
	switch f := s.funding.(type) {
	case *WalletFunding:
		if f.userId != info.UserId {
			common.SysError("wallet settlement identity mismatch")
			return
		}
	case *SubscriptionFunding:
		if f.userId != info.UserId || f.subscriptionId <= 0 || f.subscriptionId != info.SubscriptionId {
			common.SysError("invalid subscription settlement identity")
			return
		}
		subID = f.subscriptionId
	default:
		common.SysError("unsupported synchronous funding source")
		return
	}
	delta := params.Quota - s.preConsumedQuota
	var recordSubscription func(int64)
	if sub, ok := s.funding.(*SubscriptionFunding); ok {
		recordSubscription = func(applied int64) {
			sub.settledDelta = applied
			info.SubscriptionPostDelta += applied
			params.Other.ClearSubscriptionAmounts()
			appendBillingInfo(info, params.Other)
			info.SubscriptionPostDelta -= applied
		}
	}
	sample := common.BeginReportForeground(common.ReportForegroundSettlement)
	attempted, err := model.RecordSynchronousConsume(ctx, info.UserId, subID, s.preConsumedQuota, hasUsage, params, recordSubscription)
	if err != nil {
		sample.Finish(true)
		logger.LogError(ctx, "synchronous funding and consumption log transaction failed")
		// The upstream has completed. A lost acknowledgement never permits a
		// second debit, a second log, or a refund on this session.
		s.settled = true
		if attempted {
			return
		}
		// A rejected log insert rolled back the adjustment. Do not let it
		// prevent a return of unused precharge. Never retry a positive debit.
		if delta < 0 && errors.Is(err, model.ErrSynchronousLogRejected) && s.funding.Settle(delta) == nil {
			s.fundingSettled = true
			_ = s.finishSettlementLocked(delta)
		} else {
			params.Quota = s.preConsumedQuota
			params.Other.MarkFundingAdjustmentFailed()
		}
		if subID != 0 {
			params.Other.ClearSubscriptionAmounts()
			appendBillingInfo(info, params.Other)
		}
		recordSynchronousTotals(info, params.Quota, hasUsage)
		model.RecordConsumeLog(ctx, info.UserId, params)
		return
	}
	s.fundingSettled = true
	if delta != 0 {
		err = s.finishSettlementLocked(delta)
	} else {
		s.settled = true
	}
	sample.Finish(err != nil)
	if hasUsage || params.Quota > 0 {
		model.UpdateChannelUsedQuota(info.ChannelId, params.Quota)
	}
	if err != nil || params.Quota == 0 {
		return
	}
	if subID != 0 {
		checkAndSendSubscriptionQuotaNotify(info)
	} else {
		checkAndSendQuotaNotify(info)
	}
}
