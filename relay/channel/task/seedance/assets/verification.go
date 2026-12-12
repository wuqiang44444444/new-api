package assets

import (
	"errors"
	"net/http"
	"strconv"
)

var (
	ErrVerificationRedirectRequired   = errors.New("verification redirect is required")
	ErrVerificationSessionUnavailable = errors.New("verification session unavailable")
)

type VerificationRateLimitError struct{ RetryAfter string }

func (*VerificationRateLimitError) Error() string { return "verification rate limit exceeded" }
func (*VerificationRateLimitError) Unwrap() error {
	return &upstreamHTTPError{StatusCode: http.StatusTooManyRequests}
}

func verificationRateLimit(headers http.Header) error {
	limit := &VerificationRateLimitError{}
	if values := headers.Values("Retry-After"); len(values) == 1 {
		if seconds, err := strconv.ParseUint(values[0], 10, 63); err == nil {
			limit.RetryAfter = strconv.FormatUint(seconds, 10)
		}
	}
	return limit
}
