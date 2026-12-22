package model

import (
	"crypto/sha256"
	"fmt"
	"github.com/QuantumNous/new-api/common"
)

func writeObservedLog(log *Log) error {
	sample := common.BeginReportForeground(common.ReportForegroundLog)
	failed := true
	defer func() { sample.Finish(failed) }()
	result := LOG_DB.Create(log)
	err := result.Error
	if err == nil && log.Type == LogTypeConsume && !common.UsingLogDatabase(common.DatabaseTypeClickHouse) && result.RowsAffected != 1 {
		err = ErrSynchronousLogRejected
	}
	failed = err != nil
	if failed && (log.Type == LogTypeConsume || log.Type == LogTypeRefund) {
		logSettlementWriteError(log, err)
	}
	return err
}

func logSettlementWriteError(log *Log, err error) {
	key := sha256.Sum256([]byte(log.RequestId))
	common.SysError(fmt.Sprintf("settlement log write failed: occurred_at=%d type=%d request_hash=%x cause=%T", log.CreatedAt, log.Type, key[:12], err))
}
