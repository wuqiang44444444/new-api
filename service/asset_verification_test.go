package service

import (
	"testing"

	assetadapter "github.com/QuantumNous/new-api/relay/channel/task/seedance/assets"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVerificationStatusRequiresPositiveEvidence(t *testing.T) {
	for _, tc := range []struct{ state, group, session, want string }{
		{"active", "g", "", "ready"}, {"verified", "g", "s", "ready"}, {"pending", "", "", "processing"}, {"verifying", "", "", "processing"}, {"failed", "", "", "failed"},
		{"active", "", "", ""}, {"active", "  ", "", ""}, {"active", "g", "other", ""}, {"", "g", "", ""}, {"unknown", "", "", ""}, {"failed", "g", "", ""}, {"pending", "g", "", ""}, {"expired", "", "", ""},
	} {
		status, err := verificationStatus(assetadapter.VerificationResult{Status: tc.state, GroupID: tc.group, SessionID: tc.session}, "s")
		if tc.want == "" {
			require.ErrorIs(t, err, ErrAssetUpstreamError)
		} else {
			require.NoError(t, err)
		}
		assert.Equal(t, tc.want, status)
	}
}
