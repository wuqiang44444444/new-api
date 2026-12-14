package model

import (
	"crypto/sha256"
	"fmt"

	"github.com/QuantumNous/new-api/common"
)

// Never retry, roll back money, lock billing or perform an extra SQL write on
// a failed settlement log. Freeze confirmation until the gap is reviewed.
func trackBillingStatementLogWriteFailure(log *Log, writeErr error) error {
	if writeErr != nil && log != nil && (log.Type == LogTypeConsume || log.Type == LogTypeRefund) && !isNativeChannelTestLog(log.Type, log.TokenId, log.TokenName, log.Content) {
		observeStatementLogFailure(log.UserId, log.CreatedAt)
		key := sha256.Sum256([]byte(log.RequestId))
		common.SysError(fmt.Sprintf("settlement log write failed: occurred_at=%d type=%d request_hash=%x cause=%T", log.CreatedAt, log.Type, key[:12], writeErr))
	}
	return writeErr
}
