package model

import (
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// Read settlement facts before role filtering removes the calculation. Keep
// the cursor preview limited to the public meter, without pricing or identities.
func logPageImageMeters(logs []*Log) map[*Log]json.RawMessage {
	meters := make(map[*Log]json.RawMessage)
	for _, log := range logs {
		if log.Type != LogTypeConsume || (!strings.Contains(log.Other, "image_count") && !strings.Contains(log.Other, "/images/")) {
			continue
		}
		fact := customerExportScanFact(customerBillingLogScanRow(log))
		parsed := parseBillingReconciliationLog(fact)
		if parsed.billingMode != BillingReconciliationModePerImage {
			continue
		}
		log.PromptTokens, log.CompletionTokens = 0, 0
		meters[log], _ = common.Marshal(map[string]any{"billing_mode": parsed.billingMode, "billable_image_count": parsed.billableImageCount})
	}
	return meters
}

func (m *UsageAnalyticsMetrics) clearImageTokenUsage() {
	m.CacheWrites = nil
	m.TokenDetails = nil
	m.ImageInputMissingRows, m.ImageOutputMissingRows = 0, 0
	m.legacyImageInputAsOutput = 0
}

// New deliveries require final pricing. For an existing zero-token log,
// replay the original selection, which could use the initial calculation.
// Neither path changes the frozen charge or the Task's provider usage.
func (task *Task) omitImageLogTokens(existing *Log) bool {
	if task.PrivateData.ImageTask == nil || task.Status != TaskStatusSuccess {
		return false
	}
	var calculation *billingexpr.Calculation
	if existing != nil {
		if existing.PromptTokens != 0 || existing.CompletionTokens != 0 {
			return false
		}
		calculation = task.AcceptedBillingCalculation()
	} else if async := task.PrivateData.AsyncBilling; async != nil && async.CalculationSource == "settlement" && async.Calculation != nil {
		calculation = async.Calculation
	} else if bc := task.PrivateData.BillingContext; bc != nil {
		calculation = bc.SettlementCalculation
	}
	return calculation != nil && calculation.BillingUnit == billingexpr.BillingUnitRequest &&
		calculation.ImageCount != nil && *calculation.ImageCount > 0 && *calculation.ImageCount <= dto.MaxImageN
}
