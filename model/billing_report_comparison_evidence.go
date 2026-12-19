package model

func matchesBillingDelivery(task *Task, e TaskBillingDelivery, l Log) bool {
	return (task.AppID == 0 || task.AppID == l.TokenId) && matchesTaskDeliveryLog(task, e, l)
}

// The log records the frozen token. Application ownership is verified
// separately against the task and its consumption detail in V2.
func matchesTaskDeliveryLog(task *Task, e TaskBillingDelivery, l Log) bool {
	if e.BeforeQuota < 0 || e.AfterQuota < 0 || l.Quota < 0 || l.UserId != task.UserId || l.ChannelId != task.ChannelId || l.TokenId != task.PrivateData.TokenId || l.CreatedAt != e.CreatedAt {
		return false
	}
	switch e.Event {
	case "complete":
		return l.Type == LogTypeConsume && l.Quota == e.AfterQuota
	case "create":
		return e.BeforeQuota == 0 && l.Type == LogTypeConsume && l.Quota == e.AfterQuota
	case "refund", "customer_refund":
		return l.Type == LogTypeRefund && l.Quota == e.BeforeQuota-e.AfterQuota
	case "adjustment":
		if e.AfterQuota < e.BeforeQuota {
			return l.Type == LogTypeRefund && l.Quota == e.BeforeQuota-e.AfterQuota
		}
		return l.Type == LogTypeConsume && l.Quota == e.AfterQuota-e.BeforeQuota
	default:
		return false
	}
}
