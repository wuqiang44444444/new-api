package jsplugin

import (
	"errors"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
)

const verificationOperation = "get_asset_group_verification"

// A fixed protocol declares only Redirect. Selectable protocols declare the
// extra media and modes separately so their base operations stay disabled.
type SeedanceAssetVerification struct {
	Redirect                  string                      `json:"redirect,omitempty"`
	Modes                     []dto.AssetVerificationMode `json:"modes,omitempty"`
	ExcludedProviders         []string                    `json:"excludedProviders,omitempty"`
	RedirectRequiredProviders []string                    `json:"redirectRequiredProviders,omitempty"`
	Media                     []string                    `json:"media,omitempty"`
}

func (a SeedanceAssetConfiguration) validateVerification(operations map[string]bool) error {
	v := a.Verification
	invalid := errors.New("invalid asset verification declaration")
	if a.Protocol != string(dto.AssetUpstreamProtocolJDCloud) {
		if v == nil {
			return nil
		}
		if !operations[verificationOperation] || (v.Redirect != "required" && v.Redirect != "unsupported") || len(v.Modes)+len(v.Media)+len(v.ExcludedProviders)+len(v.RedirectRequiredProviders) != 0 {
			return invalid
		}
		return nil
	}
	if operations[verificationOperation] || slices.ContainsFunc(a.Media, func(m SeedanceAssetMedia) bool { return m.Kind == "real_person" }) {
		return invalid
	}
	// Older JD artifacts have only ordinary assets.
	if v == nil {
		return nil
	}
	if v.Redirect != "" || len(v.Modes) == 0 || !slices.Equal(v.Media, []string{"image"}) || !operations["create_asset"] || !operations["get_asset"] || !operations["create_asset_group"] {
		return invalid
	}
	for i, mode := range v.Modes {
		if !mode.IsValid() || !mode.Enabled() || slices.Contains(v.Modes[:i], mode) {
			return invalid
		}
	}
	for _, provider := range v.ExcludedProviders {
		if provider == "" || strings.TrimSpace(provider) != provider {
			return invalid
		}
	}
	for _, provider := range v.RedirectRequiredProviders {
		if provider == "" || strings.TrimSpace(provider) != provider || !slices.Contains(v.Modes, dto.AssetVerificationH5Redirect) ||
			slices.ContainsFunc(v.ExcludedProviders, func(p string) bool { return strings.EqualFold(p, provider) }) {
			return invalid
		}
	}
	return nil
}

// EffectiveAsset never appends into the shared compiled declaration.
func (a SeedanceAssetConfiguration) EffectiveAsset(provider string, mode dto.AssetVerificationMode) (*SeedanceAssetConfiguration, error) {
	v := a.Verification
	if !mode.Enabled() {
		if v != nil && len(v.Modes) > 0 {
			a.Verification = nil
		}
		return &a, nil
	}
	provider = strings.TrimSpace(provider)
	if v == nil || !slices.Contains(v.Modes, mode) || provider == "" || slices.ContainsFunc(v.ExcludedProviders, func(p string) bool { return strings.EqualFold(p, provider) }) {
		return nil, errors.New("asset_verification_mode is unavailable for the selected protocol or provider")
	}
	redirect := "required"
	if mode == dto.AssetVerificationH5NoRedirect {
		if slices.ContainsFunc(v.RedirectRequiredProviders, func(p string) bool { return strings.EqualFold(p, provider) }) {
			return nil, errors.New("asset_verification_mode requires H5 redirect for the selected provider")
		}
		redirect = "unsupported"
	}
	a.Operations = append(slices.Clip(a.Operations), verificationOperation)
	a.Media = slices.Clip(a.Media)
	for _, media := range v.Media {
		a.Media = append(a.Media, SeedanceAssetMedia{Kind: "real_person", MediaType: media})
	}
	a.Verification = &SeedanceAssetVerification{Redirect: redirect}
	return &a, nil
}
