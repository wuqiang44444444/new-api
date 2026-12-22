package model

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestValidBillingURLGroupKeyAcceptsOnlySummaryIdentities(t *testing.T) {
	assert.True(t, validBillingURLGroupKey("https://api.example.com"))
	assert.True(t, validBillingURLGroupKey("https://api.example.com/v1"))
	assert.True(t, validBillingURLGroupKey("http://api.example.com:8443/base"))
	assert.True(t, validBillingURLGroupKey("channel:24"))
	assert.False(t, validBillingURLGroupKey(""))
	assert.False(t, validBillingURLGroupKey("https://API.EXAMPLE.COM:443/"), "un-normalized spellings are not stored identities")
	assert.False(t, validBillingURLGroupKey("https://user:pass@api.example.com"))
	assert.False(t, validBillingURLGroupKey("https://api.example.com/?key=1"))
	assert.False(t, validBillingURLGroupKey("channel:0"))
	assert.False(t, validBillingURLGroupKey("channel:abc"))
	assert.False(t, validBillingURLGroupKey("junk"))
	assert.False(t, validBillingURLGroupKey(strings.Repeat("x", 2049)))
}
