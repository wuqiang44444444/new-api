package model

import "github.com/QuantumNous/new-api/common"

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
	return err
}
