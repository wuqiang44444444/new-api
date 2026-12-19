package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestHistoricalDurationSizeMultiplierIsNotAnotherMeter(t *testing.T) {
	for _, tc := range []struct{ name, expression, mode string }{
		{"frozen seconds and size", `v1:tier("base", param("_task.duration_seconds") * 145689.000000 * param("_task.size_multiplier"))`, "per_second"},
		{"size alone does not prove calls", `tier("base", param("_task.size_multiplier") * 145689)`, "unknown"},
		{"client size is not historical probe", `tier("base", param("_task.duration_seconds") * param("size_multiplier"))`, "unknown"},
		{"unknown probe remains unknown", `tier("base", param("_task.duration_seconds") * param("_task.other_multiplier"))`, "unknown"},
		{"undeclared usage is not a probe", `tier("base", param("_task.duration_seconds") * u("size_multiplier"))`, "unknown"},
		{"mixed seconds and tokens remain unknown", `tier("base", param("_task.duration_seconds") * param("_task.size_multiplier") + c)`, "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.mode, BillingStatementExpressionMode(tc.expression, nil))
		})
	}
}
