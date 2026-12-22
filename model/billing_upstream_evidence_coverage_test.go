package model

import (
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestUpstreamHistoricalSecondsMissingValueIsNotMissingUnit(t *testing.T) {
	expression := base64.StdEncoding.EncodeToString([]byte(`tier("video", param("_task.duration_seconds") * 1000)`))
	log := billingReconciliationLog{Type: LogTypeConsume, Other: `{"is_task":true,"expr_b64":"` + expression + `"}`}
	parsed := parseBillingReconciliationLog(log)
	seconds, missing, unitKnown := upstreamBillingSeconds(log, parsed)
	assert.Nil(t, seconds)
	assert.True(t, missing)
	assert.True(t, unitKnown)
}
