package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// Check the runner's actual registry once, without scheduling or polling jobs.
func checkStatementPauseHandlers() {
	active := make(map[string]bool)
	for _, h := range registeredSystemTaskHandlers() {
		active[h.Type()] = true
	}
	for _, kind := range []string{model.SystemTaskTypeAsyncTaskPoll, model.SystemTaskTypeImageTask, model.SystemTaskTypeTaskFundGuarantee} {
		if !active[kind] {
			common.SysError("statement pause: missing system task handler " + kind)
		}
	}
}
