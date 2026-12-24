package service

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAssetPreviewGrantIsolation(t *testing.T) {
	grant := assetPreviewGrant{UserID: 1, Library: HostedAssets, Model: "sample", ID: "fhas_1", Media: "image", Expires: time.Now().Unix() - 1}
	body, err := common.Marshal(grant)
	require.NoError(t, err)
	expired, err := common.EncryptShortLivedSecretForScope(assetPreviewPurpose, string(body))
	require.NoError(t, err)
	_, err = ReadAssetPreviewGrant(expired)
	assert.ErrorIs(t, err, ErrAssetNotFound)
	grant.Expires = time.Now().Add(time.Hour).Unix()
	body, err = common.Marshal(grant)
	require.NoError(t, err)
	unrelated, err := common.EncryptShortLivedSecretForScope("another-scope", string(body))
	require.NoError(t, err)
	_, err = ReadAssetPreviewGrant(unrelated)
	assert.ErrorIs(t, err, ErrAssetNotFound)
	for _, host := range []string{"127.0.0.1", "ark-test.tos-cn-beijing.volces.com.example.test", "ark-test.tos-cn-beijing.volces.com:8080", "example.com@ark-test.tos-cn-beijing.volces.com"} {
		assert.False(t, validJDPreviewURL("https://"+host+"/object?X-Tos-Date=a&X-Tos-Expires=b&X-Tos-Signature=c"))
	}
}
