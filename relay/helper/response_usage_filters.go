package helper

func claudeEventUsagePath(eventType string) string {
	if eventType == "message_start" {
		return "message.usage"
	}
	return "usage"
}
