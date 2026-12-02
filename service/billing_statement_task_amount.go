package service

import "github.com/QuantumNous/new-api/model"

func appendTaskStatementBillingFacts(other *model.LogOther, task *model.Task, event model.TaskBillingDelivery, logType int) {
	if original := model.TaskStatementOriginalQuota(task, event, logType); original != nil && *original >= 0 {
		other.SetAdmin(model.StatementOriginalQuotaLogKey, *original)
	}
	if mode, precharge := model.ImageStatementRefundFacts(task, event, logType); mode != "" {
		other.SetAdmin(model.StatementImageRefundModeLogKey, mode)
		other.SetAdmin(model.StatementImagePrechargeLogKey, precharge)
	}
}
