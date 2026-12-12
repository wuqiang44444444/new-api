package service

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/clienterrlog"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
)

// Video URLs retain their original encoding, query order and port. Apply the
// public network boundary with cancellable DNS under the shared deadline.
func ValidateVideoImageSource(ctx context.Context, raw string) error {
	if raw != strings.TrimSpace(raw) {
		return rejectVideoImageSource(ctx, "invalid_source_url")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return rejectVideoImageSource(ctx, "invalid_source_url")
	}
	port := 443
	if u.Port() != "" {
		port, err = strconv.Atoi(u.Port())
		if err != nil || port < 1 || port > 65535 {
			return rejectVideoImageSource(ctx, "invalid_source_url")
		}
	}
	guard, err := common.NewSSRFProtectionFromFetchSetting(false, false, false, nil, nil, []string{strconv.Itoa(port)}, true)
	host := u.Hostname()
	if err != nil || guard.ValidateNetworkTarget(host, port) != nil {
		return rejectVideoImageSource(ctx, "unsafe_network_target")
	}
	if net.ParseIP(host) != nil {
		return nil
	}
	resolver, err := protectedFetchResolver(os.Getenv("PROTECTED_FETCH_DNS_SERVER"))
	if err != nil {
		return rejectVideoImageSource(ctx, "dns_configuration_invalid")
	}
	return validateVideoImageAddresses(ctx, host, resolver, guard)
}

func validateVideoImageAddresses(ctx context.Context, host string, resolver ssrfResolver, guard *common.SSRFProtection) error {
	ips, err := resolver.LookupIPAddr(ctx, host)
	if err != nil || len(ips) == 0 {
		return rejectVideoImageSource(ctx, "dns_resolution_failed")
	}
	for _, ip := range ips {
		if guard.ValidateResolvedIP(host, ip.IP) != nil {
			return rejectVideoImageSource(ctx, "unsafe_resolved_address")
		}
	}
	return nil
}

// The shared preparation deadline owns cancellation and its 504 projection.
func rejectVideoImageSource(ctx context.Context, reason string) error {
	if ctx.Err() == nil {
		clienterrlog.Attach(ctx, clienterrlog.Report{Stage: "source_validation", Reason: reason})
	}
	return ErrUnsafeAssetURL
}

// Reject only definite shortfalls. The normal atomic hold still decides
// subscription eligibility, resets, overflow and concurrent balance changes.
func CheckVideoImageFunding(ctx context.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	quota := info.PriceData.Quota
	if info.QuotaClamp != nil || quota < 0 {
		clienterrlog.Attach(ctx, clienterrlog.Report{Stage: "funding_preflight", Reason: "invalid_video_price"})
		return TaskErrorWrapperLocal(errors.New("invalid video price"), "model_price_error", http.StatusBadRequest)
	}
	if info.PriceData.FreeModel {
		return nil
	}
	err := model.CheckVideoImageFunding(ctx, info.UserId, info.TokenId, info.IsPlayground, quota, common.NormalizeBillingPreference(info.UserSetting.BillingPreference))
	if err == nil {
		return nil
	}
	// Reuse the billing reason vocabulary without issuing wallet notices
	// or treating this read-only preflight as an attempted hold.
	reason := quotaRejectionReason(err)
	if reason == "" {
		if ctx.Err() == nil {
			clienterrlog.Attach(ctx, clienterrlog.Report{Stage: "funding_preflight", Reason: "funding_check_unavailable"})
		}
		return TaskErrorWrapperLocal(errors.New("funding check unavailable"), "internal_error", http.StatusServiceUnavailable)
	}
	clienterrlog.Attach(ctx, clienterrlog.Report{Stage: "funding_preflight", Reason: reason})
	return TaskErrorWrapperLocal(errors.New("insufficient quota"), string(types.ErrorCodeInsufficientUserQuota), http.StatusForbidden)
}
