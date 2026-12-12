package middleware

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAssetGroupAccessLogHidesCredentialOnErrors(t *testing.T) {
	var output bytes.Buffer
	previous := gin.DefaultWriter
	gin.DefaultWriter = &output
	t.Cleanup(func() { gin.DefaultWriter = previous })
	engine := gin.New()
	SetUpLogger(engine)
	engine.GET("/v1/asset-groups/:id", func(c *gin.Context) {
		assert.Equal(t, "sensitive", c.Param("id"))
		c.Status(http.StatusBadRequest)
	})
	for _, path := range []string{"/v1/asset-groups/sensitive", "/v1/asset-groups/sensitive?verification_session=true&model=private", "/v1/%61sset-groups/sensitive%2Fbad?malformed=%ZZ"} {
		output.Reset()
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		require.GreaterOrEqual(t, rec.Code, 400)
		assert.Contains(t, output.String(), "GET /v1/asset-groups/{id}")
		assert.NotContains(t, output.String(), "sensitive")
		assert.NotContains(t, output.String(), "private")
	}
}
