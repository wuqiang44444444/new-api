package service

import (
	"context"
	"net"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/clienterrlog"
	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVideoImageConfiguredDNSFailsClosed(t *testing.T) {
	t.Setenv("PROTECTED_FETCH_DNS_SERVER", "invalid")
	ctx := context.Background()
	require.ErrorIs(t, ValidateVideoImageSource(ctx, "https://example.org/input.png"), ErrUnsafeAssetURL)
	require.ErrorIs(t, ValidateVideoImageSource(ctx, "https://127.0.0.1/input.png"), ErrUnsafeAssetURL)
	require.NoError(t, ValidateVideoImageSource(ctx, "https://1.1.1.1/input.png"))
}

func TestVideoImageDNSDiagnostics(t *testing.T) {
	guard, err := common.NewSSRFProtectionFromFetchSetting(false, false, false, nil, nil, []string{"443"}, true)
	require.NoError(t, err)
	public := net.IPAddr{IP: net.ParseIP("1.1.1.1")}
	restricted := net.IPAddr{IP: net.ParseIP("127.0.0.1")}
	resolver := staticSSRFResolver{
		"empty.invalid":  {},
		"mixed.invalid":  {public, restricted},
		"public.invalid": {public},
	}
	for _, tc := range []struct{ host, reason string }{
		{"unresolved.invalid", "dns_resolution_failed"},
		{"empty.invalid", "dns_resolution_failed"},
		{"mixed.invalid", "unsafe_resolved_address"},
		{"public.invalid", ""},
	} {
		t.Run(tc.host, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/", nil)
			clienterrlog.Recorder()(c)
			ctx := c.Request.Context()
			err := validateVideoImageAddresses(ctx, tc.host, resolver, guard)
			report, ok := clienterrlog.PeekReport(ctx)
			require.True(t, ok)
			if tc.reason == "" {
				require.NoError(t, err)
				assert.Empty(t, report.Stage)
				return
			}
			require.ErrorIs(t, err, ErrUnsafeAssetURL)
			assert.Equal(t, "source_validation", report.Stage)
			assert.Equal(t, tc.reason, report.Reason)
			assert.Empty(t, report.Detail)
		})
	}
}
