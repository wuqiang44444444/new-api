package service

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAssetActionEvidenceScope(t *testing.T) {
	env := setupEvidenceTestEnv(t)
	db, err := env.db.DB()
	require.NoError(t, err)
	t.Cleanup(func() {
		drainImageEvidence(t)
		require.NoError(t, db.Close())
	})
	const path = "/?Action=GetAsset&Version=2024-01-01"
	for _, tc := range []struct {
		method, path     string
		registered, want bool
	}{
		{http.MethodPost, path, true, true},
		{http.MethodPost, path, false, false},
		{http.MethodGet, path, true, false},
		{http.MethodPost, "/", true, false},
		{http.MethodPost, "/?Action=Unknown&Version=2024-01-01", true, false},
		{http.MethodPost, path + "&Action=GetAssetGroup", true, false},
	} {
		engine := gin.New()
		engine.Use(APIRequestEvidence())
		var captured bool
		handler := func(c *gin.Context) {
			captured = HasAPIRequestEvidence(c.Request.Context())
			c.Status(http.StatusNoContent)
		}
		if tc.registered {
			engine.Handle(tc.method, "/", handler)
		} else {
			engine.NoRoute(handler)
		}
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		require.Equal(t, http.StatusNoContent, w.Code)
		assert.Equal(t, tc.want, captured, "%s %s registered=%t", tc.method, tc.path, tc.registered)
	}
}
