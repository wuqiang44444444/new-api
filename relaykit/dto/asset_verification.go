package dto

type AssetVerificationMode string

const (
	AssetVerificationNone         AssetVerificationMode = "none"
	AssetVerificationH5Redirect   AssetVerificationMode = "h5_redirect"
	AssetVerificationH5NoRedirect AssetVerificationMode = "h5_no_redirect"
)

func (mode AssetVerificationMode) IsValid() bool {
	return mode == "" || mode == AssetVerificationNone || mode == AssetVerificationH5Redirect || mode == AssetVerificationH5NoRedirect
}

func (mode AssetVerificationMode) Enabled() bool {
	return mode != "" && mode != AssetVerificationNone
}

type PublicAssetVerification struct {
	Redirect string `json:"redirect"`
}
