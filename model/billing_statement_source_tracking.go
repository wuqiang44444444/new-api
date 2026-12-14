package model

import (
	"context"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Recognize historical failure markers without consulting the retired table.
const billingStatementSourceRevisionUnavailable = "source revision unavailable; verification required"

var statementLogFailures sync.Map
var statementFailureWake = make(chan struct{}, 1)
var statementFailureWorker sync.Once

type statementFailureScope struct {
	db    *gorm.DB
	user  int
	month int64
}

// A failed write must never add a synchronous SQL call to settlement. Coalesce
// failures for the same customer month until the worker durably marks the gap.
func observeStatementLogFailure(user int, at int64) {
	var month int64
	if at > 0 {
		month = naturalMonthStartAt(at)
	}
	statementLogFailures.Store(statementFailureScope{DB, max(0, user), month}, true)
	select {
	case statementFailureWake <- struct{}{}:
	default:
	}
}

func statementLogFailed(user int, month int64) bool {
	for _, key := range []statementFailureScope{{DB, user, month}, {DB, user, 0}, {DB, 0, month}, {DB, 0, 0}} {
		if _, found := statementLogFailures.Load(key); found {
			return true
		}
	}
	return false
}

func persistStatementFailures(ctx context.Context, db *gorm.DB) error {
	var err error
	statementLogFailures.Range(func(k, _ any) bool {
		key := k.(statementFailureScope)
		if key.db != db {
			return true
		}
		err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if _, err := lockBillingStatementMaintenanceTx(ctx, tx); err != nil {
				return err
			}
			if err := upsertBillingStatementRetentionTx(tx, key.user, key.month, BillingStatementRetentionPartial, billingStatementSourceLogWriteFailed, nowSeconds()); err != nil {
				return err
			}
			return tx.Create(&BillingStatementAudit{Action: "source_log_failure", IdempotencyKey: billingSourceReviewKey(key.user, key.month), Result: "partial", CreatedAt: nowSeconds()}).Error
		})
		if err == nil {
			statementLogFailures.Delete(key)
		}
		return err == nil
	})
	return err
}

func startStatementFailureWorker(db *gorm.DB) {
	statementFailureWorker.Do(func() {
		go func() {
			for range statementFailureWake {
				for {
					ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
					err := persistStatementFailures(ctx, db)
					cancel()
					if err == nil {
						break
					}
					common.SysError("statement coverage gap not durably recorded; confirmation remains blocked")
					time.Sleep(10 * time.Second)
				}
			}
		}()
	})
}

func checkStatementGaps(tx *gorm.DB, user int, month int64) error {
	if statementLogFailed(user, month) {
		return ErrBillingStatementSourceIncomplete
	}
	var gaps int64
	if err := tx.Model(&BillingStatementRetention{}).Where("user_id IN ? AND period_start IN ? AND status = ?", []int{0, user}, []int64{0, month}, BillingStatementRetentionPartial).Count(&gaps).Error; err != nil {
		return err
	}
	if gaps > 0 {
		return ErrBillingStatementSourceIncomplete
	}
	return nil
}
