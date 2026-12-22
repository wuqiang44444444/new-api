package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNormalizeBillingURLGroupKeyEquivalenceRules(t *testing.T) {
	tests := []struct {
		name   string
		rawURL string
		want   string
	}{
		{name: "trailing slash equals bare host", rawURL: "https://api.example.com/", want: "https://api.example.com"},
		{name: "scheme and host case fold", rawURL: "HTTPS://API.EXAMPLE.COM:443", want: "https://api.example.com"},
		{name: "bare host equals itself", rawURL: "https://api.example.com", want: "https://api.example.com"},
		{name: "path trailing slash is stripped", rawURL: "https://api.example.com/v1/", want: "https://api.example.com/v1"},
		{name: "different paths stay separate", rawURL: "https://api.example.com/v2", want: "https://api.example.com/v2"},
		{name: "encoded slash is not a path separator", rawURL: "https://api.example.com/team%2Fprod/", want: "https://api.example.com/team%2Fprod"},
		{name: "encoded trailing slash remains part of identity", rawURL: "https://api.example.com/team%2F", want: "https://api.example.com/team%2F"},
		{name: "IPv6 default port retains brackets", rawURL: "https://[::1]:443/", want: "https://[::1]"},
		{name: "non-default port stays in the identity", rawURL: "https://api.example.com:8443", want: "https://api.example.com:8443"},
		{name: "default http port is stripped", rawURL: "http://api.example.com:80", want: "http://api.example.com"},
		{name: "http and https stay separate", rawURL: "http://api.example.com", want: "http://api.example.com"},
		{name: "credentials block grouping", rawURL: "https://user:pass@api.example.com", want: ""},
		{name: "query blocks grouping", rawURL: "https://api.example.com/v1?key=1", want: ""},
		{name: "fragment blocks grouping", rawURL: "https://api.example.com#section", want: ""},
		{name: "empty URL cannot form an identity", rawURL: "", want: ""},
		{name: "unparseable text is not a URL identity", rawURL: "not a url", want: ""},
		{name: "non-http scheme, empty and unparseable URLs cannot form a group identity", rawURL: "ftp://api.example.com", want: ""},
		{rawURL: "", want: ""},
		{rawURL: "   ", want: ""},
		{rawURL: "not a url", want: ""},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := normalizeBillingURLGroupKey(test.rawURL)
			assert.Equal(t, test.want, got)
		})
	}
}
