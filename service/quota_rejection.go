package service

import (
	"errors"

	"github.com/QuantumNous/new-api/clienterrlog"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

// quotaRejection preserves the public error message while carrying the
// confirmed failure source to the final diagnostic boundary.
type quotaRejection struct {
	error
	reason string
}

func (err quotaRejection) Unwrap() error { return err.error }

func quotaRejectionReason(err error) string {
	var rejected quotaRejection
	switch {
	case errors.As(err, &rejected):
		return rejected.reason
	case errors.Is(err, model.ErrTaskAttemptTokenQuota):
		return clienterrlog.APIKeyQuotaInsufficient
	case errors.Is(err, model.ErrTaskAttemptWalletFallbackRejected):
		return clienterrlog.WalletQuotaInsufficient
	case errors.Is(err, model.ErrTaskAttemptSubscriptionUnavailable):
		return clienterrlog.SubscriptionQuotaInsufficient
	case errors.Is(err, model.ErrTaskAttemptInsufficientQuota):
		return clienterrlog.WalletQuotaInsufficient
	default:
		return ""
	}
}

func ObserveQuotaRejection(c *gin.Context, err error) bool {
	reason := quotaRejectionReason(err)
	if reason == "" {
		return false
	}
	clienterrlog.Attach(c.Request.Context(), clienterrlog.Report{
		Stage: "billing_preconsume", Reason: reason,
	})
	if reason == clienterrlog.WalletQuotaInsufficient {
		enqueueWalletRejectionNotice(c.GetInt("id"))
	}
	return true
}
