package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestStatementClassifiesDurationWithoutInventingTokenOrCallUsage(t *testing.T) {
	for _, tc := range []struct {
		name, expression, mode string
		units                  map[string]string
	}{
		{"historical duration", `param("_task.has_video_input") == true ? tier("video", param("_task.duration_seconds") * 200000) : tier("base", param("_task.duration_seconds") * 100000)`, "per_second", nil},
		{"declared seconds", `tier("base", u("meter") * 0.4)`, "per_second", map[string]string{"meter": "second"}},
		{"duration with enum", `u("resolution") == "720p" ? tier("hd", u("meter") * 0.4) : tier("sd", u("meter") * 0.2)`, "per_second", map[string]string{"meter": "second", "resolution": "enum"}},
		{"undeclared seconds", `tier("base", u("seconds") * 0.4)`, "unknown", nil},
		{"client parameter is not a unit", `tier("base", param("duration_seconds") * 0.4)`, "unknown", nil},
		{"mixed token and seconds", `tier("base", c + param("_task.duration_seconds") * 100000)`, "unknown", nil},
		{"mixed declared and token variables", `tier("base", c + u("meter"))`, "unknown", map[string]string{"meter": "second"}},
		{"dynamic meter", `tier("base", u(param("unit")))`, "unknown", map[string]string{"seconds": "second"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.mode, BillingStatementExpressionMode(tc.expression, tc.units))
		})
	}
}
