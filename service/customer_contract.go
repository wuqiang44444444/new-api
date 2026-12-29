package service

import (
	"errors"
	"fmt"
	"math"
	"strings"

	hosttypes "github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
)

var (
	ErrCustomerContractUnavailable = errors.New("customer contract unavailable")
)

// ParseCustomerContractRatio accepts the admin UI's decimal, percentage and
// Chinese-discount notation, then returns the canonical eight-decimal fixed
// point value used by persistence and billing.
func ParseCustomerContractRatio(raw string) (int64, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return 0, fmt.Errorf("contract ratio is required")
	}
	scale := hosttypes.CustomerContractRatioScale
	switch {
	case strings.HasSuffix(value, "%"):
		value = strings.TrimSpace(strings.TrimSuffix(value, "%"))
		scale /= 100
	case strings.HasSuffix(value, "折"):
		value = strings.TrimSpace(strings.TrimSuffix(value, "折"))
		scale /= 10
	}
	parsed, err := decimal.NewFromString(value)
	if err != nil {
		return 0, fmt.Errorf("invalid contract ratio: %w", err)
	}
	if parsed.Sign() <= 0 {
		return 0, fmt.Errorf("contract ratio must be greater than zero")
	}
	scaled := parsed.Mul(decimal.NewFromInt(scale))
	// Reject extreme exponents before rescaling or converting to signed BIGINT.
	digits := int64(scaled.NumDigits()) + int64(scaled.Exponent())
	if digits < 1 || digits > 19 || scaled.GreaterThan(decimal.NewFromInt(math.MaxInt64)) {
		return 0, fmt.Errorf("contract ratio is outside the supported range")
	}
	if !scaled.Equal(scaled.Truncate(0)) {
		return 0, fmt.Errorf("contract ratio supports at most eight decimal places")
	}
	return scaled.IntPart(), nil
}

func FormatCustomerContractRatio(units int64) (string, error) {
	if units <= 0 {
		return "", fmt.Errorf("invalid contract ratio units")
	}
	return decimal.NewFromInt(units).
		Div(decimal.NewFromInt(hosttypes.CustomerContractRatioScale)).
		String(), nil
}

func ApplyCustomerContractRatio(value decimal.Decimal, fact *hosttypes.ContractBillingFact) (decimal.Decimal, error) {
	if fact == nil {
		return value, nil
	}
	ratio := fact.RatioDecimal()
	if ratio.IsZero() {
		return decimal.Zero, fmt.Errorf("invalid customer contract billing fact")
	}
	return value.Mul(ratio), nil
}
