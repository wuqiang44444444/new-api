package model

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
)

const TaskCreateRequestIDLogKey = "task_create_request_id"
const taskBillingDeliveryRequestPrefix = "task-billing:"

func upstreamRequestIDFromLog(log Log) string {
	if !strings.HasPrefix(log.RequestId, taskBillingDeliveryRequestPrefix) {
		return log.RequestId
	}
	var other struct {
		Admin struct {
			RequestID string `json:"task_create_request_id"`
		} `json:"admin_info"`
	}
	if common.UnmarshalJsonStr(log.Other, &other) == nil {
		if requestID := upstreamTaskCreateRequestID(other.Admin.RequestID); requestID != "" {
			return requestID
		}
	}
	// Historical delivery logs did not include the original request ID.
	return log.RequestId
}

func upstreamTaskCreateRequestID(requestID string) string {
	requestID = strings.TrimSpace(requestID)
	if len(requestID) > 64 || strings.HasPrefix(requestID, taskBillingDeliveryRequestPrefix) {
		return ""
	}
	return requestID
}
