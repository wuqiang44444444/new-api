package model

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// CheckVideoImageFunding checks only definite shortfalls under the shared
// image deadline. It reads no credentials and neither selects nor reserves funds.
func CheckVideoImageFunding(ctx context.Context, userID, tokenID int, playground bool, quota int, preference string) error {
	db := DB.WithContext(ctx)
	if quota == 0 && (preference == "wallet_only" || preference == "wallet_first") {
		return nil
	}
	tokenCoversMinimum := true
	if !playground {
		var token Token
		if err := db.Select("unlimited_quota", "remain_quota").Where("id = ? AND user_id = ?", tokenID, userID).Take(&token).Error; err != nil {
			return err
		}
		tokenCoversMinimum = token.UnlimitedQuota || token.RemainQuota >= 1
		if quota > 0 && !token.UnlimitedQuota && token.RemainQuota < quota {
			return ErrTaskAttemptTokenQuota
		}
	}
	if preference == "wallet_first" || preference == "wallet_only" {
		var user User
		if err := db.Select("quota").Where("id = ?", userID).Take(&user).Error; err != nil {
			return err
		}
		if user.Quota >= quota {
			return nil
		}
		if preference == "wallet_only" {
			return ErrTaskAttemptInsufficientQuota
		}
	}
	now := common.GetTimestamp()
	var subscriptions []UserSubscription
	if err := db.Where("user_id = ? AND status = ? AND end_time > ?", userID, "active", now).Find(&subscriptions).Error; err != nil {
		return err
	}
	if len(subscriptions) > 0 && !tokenCoversMinimum {
		return ErrTaskAttemptTokenQuota
	}
	amount := int64(max(1, quota))
	allowWallet := preference == "subscription_first"
	for _, sub := range subscriptions {
		if !sub.AllowWalletOverflow {
			allowWallet = false
		}
		if sub.coversTaskQuota(amount) {
			return nil
		}
		// Only the transaction advances resets. Compare the first due boundary
		// using the same plan and calendar as maybeResetUserSubscriptionWithPlanTx.
		if sub.AmountTotal < amount || sub.NextResetTime > now {
			continue
		}
		plan, err := getSubscriptionPlanByIdTx(db, sub.PlanId)
		if err != nil {
			return err
		}
		base := sub.LastResetTime
		if base <= 0 {
			base = sub.StartTime
		}
		if next := calcNextResetTime(time.Unix(base, 0), plan, sub.EndTime); next > 0 && next <= now {
			return nil
		}
	}
	if !allowWallet {
		// A wallet-first request reached this point only after its wallet
		// and all subscription alternatives fell short.
		if preference == "wallet_first" {
			return ErrTaskAttemptInsufficientQuota
		}
		return ErrTaskAttemptSubscriptionUnavailable
	}
	if quota == 0 {
		return nil
	}
	var user User
	if err := db.Select("quota").Where("id = ?", userID).Take(&user).Error; err != nil {
		return err
	}
	if user.Quota < quota {
		return ErrTaskAttemptInsufficientQuota
	}
	return nil
}
