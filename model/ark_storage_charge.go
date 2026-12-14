package model

import (
	"encoding/json"
	"strings"
)

func isArkStorageCharge(requestID string, createdAt int64, other map[string]json.RawMessage) bool {
	if billingBreakdownString(other["billing_event"]) != ArkCacheBillingMode ||
		(requestID != "" && !strings.HasPrefix(requestID, "ark-storage:")) {
		return false
	}
	hour, hourKnown := billingBreakdownNonNegativeInt(other["hour_start"])
	end, endKnown := billingBreakdownNonNegativeInt(other["hour_end"])
	return hourKnown && endKnown && hour == createdAt && hour%3600 == 0 && end-hour == 3600 &&
		billingBreakdownString(other["storage_unit"]) == "token_hour"
}
