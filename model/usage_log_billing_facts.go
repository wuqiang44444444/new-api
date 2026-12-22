package model

import (
	"context"
	"strings"
)

// Legacy log pages open the detail dialog from the list payload. They can
// project recorded amounts directly, including from a ClickHouse log source.
func attachUsageLogPageBillingFacts(logs []*Log) error {
	for _, log := range logs {
		if err := attachUsageLogBillingFacts(log, nil); err != nil {
			return err
		}
	}
	return nil
}

// Project customer-safe facts from the authorized log before role formatting.
// A derived report cannot supply missing evidence for an original event.
func attachUsageLogBillingFacts(log *Log, detail context.Context) error {
	if log.Type != LogTypeConsume {
		return nil
	}
	scanned := customerBillingLogScanRow(log)
	fact := customerExportScanFact(scanned)
	parsed := parseBillingReconciliationLog(fact)
	// Only an exact task and delivery match can distinguish a refunded
	// precharge from a free completion on an older zero-quota event.
	if detail != nil && log.Quota == 0 && strings.HasPrefix(log.RequestId, taskBillingDeliveryRequestPrefix) && strings.HasSuffix(log.RequestId, ":complete") {
		if err := recoverDeliveredCustomerOriginal(detail, fact, &parsed); err != nil {
			return err
		}
	}
	row := buildCustomerExportRow(scanned, fact, parsed)
	return setBillingLogFacts(log, row)
}
