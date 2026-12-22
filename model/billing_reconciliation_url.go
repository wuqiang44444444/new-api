package model

import (
	"fmt"
	"net/url"
	"strings"
)

// billingURLGroupChannelFallbackPrefix marks the per-channel group of a
// channel whose base URL is missing, unreadable or unsafe to merge (deleted
// channel, credentials, query or fragment). Normalized URLs always start with
// a scheme, so the prefix cannot collide with an identified URL group.
const billingURLGroupChannelFallbackPrefix = "channel:"

func billingURLGroupIdentity(channel Channel, found bool, channelId int) (string, string) {
	if found {
		if normalized := normalizeBillingURLGroupKey(channel.GetBaseURL()); normalized != "" {
			return normalized, normalized
		}
	}
	fallbackKey := fmt.Sprintf("%s%d", billingURLGroupChannelFallbackPrefix, channelId)
	displayName := strings.TrimSpace(channel.Name)
	if displayName == "" {
		displayName = fmt.Sprintf("Channel #%d", channelId)
	}
	return fallbackKey, displayName
}

// normalizeBillingURLGroupKey canonicalizes only the parts of a base URL that
// are unambiguously equivalent — scheme and host case, the scheme's default
// port and trailing slashes in the path. Protocol, explicit non-default port
// and base path stay part of the identity. It returns an empty string for
// URLs that are missing, unparseable or unsafe to treat as one identity
// (credentials, query parameters or fragment), so callers keep those channels
// in separate per-channel groups and never display the sensitive parts.
func normalizeBillingURLGroupKey(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return ""
	}
	if (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Opaque != "" ||
		parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return ""
	}
	host := parsed.Hostname()
	if host == "" {
		return ""
	}
	port := parsed.Port()
	if (parsed.Scheme == "http" && port == "80") || (parsed.Scheme == "https" && port == "443") {
		port = ""
	}
	hostPart := strings.ToLower(host)
	if strings.Contains(host, ":") {
		hostPart = "[" + hostPart + "]"
	}
	if port != "" {
		hostPart += ":" + port
	}
	escapedPath := strings.TrimRight(parsed.EscapedPath(), "/")
	path, err := url.PathUnescape(escapedPath)
	if err != nil {
		return ""
	}
	normalized := url.URL{Scheme: parsed.Scheme, Host: hostPart, Path: path, RawPath: escapedPath}
	return normalized.String()
}

// providerChannelDiscountProjection renders a channel-month record for
// display: a copied month points at its source month, a migrated month points
// at the migration, and everything else is a plain database value.
func providerChannelDiscountProjection(record ProviderChannelBillingDiscount) ProviderBillingDiscountProjection {
	source := "database"
	sourcePeriod := record.PeriodStart
	if record.Reason == reasonChannelDiscountDefault {
		source = "default"
	} else if strings.HasPrefix(record.Reason, reasonChannelDiscountMigrated) {
		source = "migrated"
		sourcePeriod = record.PeriodStart
	} else if record.CopiedFromPeriod > 0 && record.Version <= 1 {
		source = "previous_period"
		sourcePeriod = record.CopiedFromPeriod
	}
	projection := ProviderBillingDiscountProjection{Value: record.Discount, Version: record.Version, Source: source, SourcePeriod: sourcePeriod}
	if len(record.Changes) > 0 {
		projection.PeriodStart = record.PeriodStart
		projection.Changes = record.Changes
	}
	return projection
}
