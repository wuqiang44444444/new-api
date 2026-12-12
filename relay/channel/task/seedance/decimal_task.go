package seedance

import (
	"math"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// Only Vidu and the JD decimal envelope accept quoted integer fields.
// Parse before JavaScript can round values or hide fractional/exponent notation.
var decimalTaskFields = []struct {
	wire, canonical string
	min, max        int64
}{
	{"seed", "seed", -1, math.MaxInt32},
	{"duration", "duration", 0, 60},
	{"created_at", "created_at", 0, math.MaxInt64},
	{"updated_at", "updated_at", 0, math.MaxInt64},
	{"frames_per_second", "framespersecond", 0, 120},
	{"execution_expires_after", "execution_expires_after", 0, 259200},
}

func decimalTaskInteger(raw common.RawMessage, minimum, maximum int64) (int64, bool) {
	value := string(raw)
	if len(value) > 0 && value[0] == '"' {
		if common.Unmarshal(raw, &value) != nil {
			return 0, false
		}
	}
	digits := value
	if minimum < 0 && strings.HasPrefix(digits, "-") {
		digits = digits[1:]
	}
	if len(digits) == 0 || len(digits) > 19 || (len(digits) > 1 && digits[0] == '0') {
		return 0, false
	}
	for _, digit := range digits {
		if digit < '0' || digit > '9' {
			return 0, false
		}
	}
	number, err := strconv.ParseInt(value, 10, 64)
	return number, err == nil && number >= minimum && number <= maximum
}
