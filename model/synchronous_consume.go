package model

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// An INSERT rejection happens before COMMIT. No funding adjustment from
// this transaction can have taken effect.
var ErrSynchronousLogRejected = errors.New("synchronous consumption log rejected")

// RecordSynchronousConsume writes the final funding delta, user totals and the
// actual consumption together. A true return on error means COMMIT was attempted:
// neither the adjustment nor a substitute log can safely be retried.
func RecordSynchronousConsume(c *gin.Context, userID, subscriptionID, precharged int, hasUsage bool, params RecordConsumeLogParams, recordSubscription func(int64)) (commitAttempted bool, err error) {
	if DB == nil || DB != LOG_DB || userID <= 0 || params.Quota < 0 || precharged < 0 || subscriptionID < 0 {
		return false, errors.New("invalid synchronous consumption")
	}
	// Resolve settings and freeze the log before borrowing the transaction's connection.
	log := prepareConsumeLog(c, userID, params)
	ensureLogRequestId(log)
	delta := params.Quota - precharged
	// Debit the hot cache before the write, exactly as in SettleWalletQuota.
	// An ambiguous result must invalidate, never apply a guessed inverse.
	cached := false
	if subscriptionID == 0 && delta > 0 && common.RedisEnabled {
		result, cacheErr := cacheApplyUserQuotaDelta(userID, -int64(delta))
		cached = cacheErr == nil && result == cacheQuotaOK
		if cacheErr != nil {
			common.SysError("wallet cache settlement unavailable")
		}
	}
	var uncovered int64
	var attemptedLog, inserted bool
	var sample common.ReportForegroundSample
	err = DB.Transaction(func(tx *gorm.DB) error {
		if subscriptionID != 0 {
			applied, err := settleSubscriptionDeltaTx(tx, subscriptionID, userID, int64(delta))
			if err != nil {
				return err
			}
			if recordSubscription != nil {
				recordSubscription(applied)
				log.Other = params.Other.JSONString()
			}
			uncovered = int64(delta) - applied
		}
		updates := map[string]any{}
		user := tx.Model(&User{}).Where("id = ?", userID)
		if subscriptionID == 0 && delta != 0 {
			if delta < 0 {
				if err := common.ValidateWalletQuota(-delta); err != nil {
					return err
				}
				user = user.Where("quota <= ?", common.MaxWalletQuota+delta)
			}
			updates["quota"] = gorm.Expr("quota - ?", delta)
		}
		if params.Quota > 0 {
			updates["used_quota"] = gorm.Expr("used_quota + ?", params.Quota)
		}
		if hasUsage {
			updates["request_count"] = gorm.Expr("request_count + ?", 1)
		}
		// Prepare and insert the log before locking the hot wallet row.
		// Rollback removes it if the wallet or user counter write fails.
		attemptedLog = true
		sample = common.BeginReportForeground(common.ReportForegroundLog)
		if result := tx.Create(log); result.Error != nil || result.RowsAffected != 1 {
			return errors.Join(ErrSynchronousLogRejected, result.Error)
		}
		inserted = true
		if len(updates) > 0 {
			result := user.Updates(updates)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return gorm.ErrRecordNotFound
			}
		}
		commitAttempted = true
		return nil
	})
	if err == nil && uncovered > 0 {
		common.SysLog(common.LogText("subscription %d exhausted at settlement, %d quota of the final delta uncovered", subscriptionID, uncovered))
	}
	if attemptedLog {
		sample.Finish(err != nil)
	}
	if subscriptionID == 0 && delta != 0 && common.RedisEnabled {
		switch {
		case err != nil && commitAttempted:
			if invalidateUserCache(userID) != nil {
				common.SysError("wallet settlement cache invalidation failed")
			}
		case err != nil && cached:
			if _, e := cacheApplyUserQuotaDelta(userID, int64(delta)); e != nil {
				common.SysError("wallet cache compensation failed")
			}
		case err == nil && delta < 0:
			if e := cacheIncrUserQuota(userID, -int64(delta)); e != nil {
				common.SysError("wallet cache credit failed")
			}
		}
	}
	if err != nil {
		if attemptedLog && (!inserted || commitAttempted) {
			trackBillingStatementLogWriteFailure(log, err)
		}
		return commitAttempted, err
	}
	common.SetContextKey(c, constant.ContextKeyConsumeLog, &params)
	exportConsumeQuota(log, params)
	return true, nil
}

// A failed adjustment can only attest to the amount already reserved.
func (o *LogOther) MarkFundingAdjustmentFailed() {
	if o == nil {
		return
	}
	delete(o.adminInfo, StatementOriginalQuotaLogKey)
	o.SetAdmin(StatementFundingAdjustmentFailedKey, true)
}

// ClearSubscriptionAmounts drops the provisional values before the final
// subscription delta is rendered. A full return omits both zero fields.
func (o *LogOther) ClearSubscriptionAmounts() {
	if o != nil {
		delete(o.public, "subscription_post_delta")
		delete(o.public, "subscription_consumed")
	}
}
