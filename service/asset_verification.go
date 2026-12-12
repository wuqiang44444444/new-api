package service

import (
	"strings"

	assetadapter "github.com/QuantumNous/new-api/relay/channel/task/seedance/assets"
)

type VerificationRateLimitError = assetadapter.VerificationRateLimitError

var ErrVerificationSessionUnavailable = assetadapter.ErrVerificationSessionUnavailable

func validVerificationEntry(result assetadapter.VerificationResult, now int64) bool {
	if strings.TrimSpace(result.SessionID) == "" || result.GroupID != "" || (result.ExpiresAt != 0 && (result.ExpiresAt <= now || result.ExpiresAt > 253402300799)) {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(result.Status)) {
	case "", "pending", "processing", "verifying":
		return true
	}
	return false
}

// Unlike ordinary asset reads, an ambiguous reply must never bind a person
// or be turned into an instruction to keep polling.
func verificationStatus(result assetadapter.VerificationResult, session string) (string, error) {
	if result.SessionID != "" && result.SessionID != session {
		return "", ErrAssetUpstreamError
	}
	status := strings.ToLower(strings.TrimSpace(result.Status))
	if strings.TrimSpace(result.GroupID) != "" && normalizeAssetStatus(status) == "ready" {
		return "ready", nil
	}
	if result.GroupID == "" {
		switch status {
		case "pending", "processing", "verifying":
			return "processing", nil
		case "failed", "rejected", "cancelled", "canceled":
			return "failed", nil
		}
	}
	return "", ErrAssetUpstreamError
}
