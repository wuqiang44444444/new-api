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

// The Task retains provider usage for audit. Only settled, per-image delivery
// rows omit tokens; a token-priced tier of the same model keeps its usage.
func (task *Task) settledPerImage() bool {
	if task.PrivateData.ImageTask == nil || task.Status != TaskStatusSuccess {
		return false
	}
	calculation := task.AcceptedBillingCalculation()
	return calculation != nil && calculation.BillingUnit == billingexpr.BillingUnitRequest &&
		calculation.ImageCount != nil && *calculation.ImageCount > 0 && *calculation.ImageCount <= dto.MaxImageN
}
