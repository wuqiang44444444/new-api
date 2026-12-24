package controller

import (
	"errors"
	"io"
	"net/http"
	"regexp"

	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

var assetPreviewRange = regexp.MustCompile(`^bytes=([0-9]{1,19}-[0-9]{0,19}|-[0-9]{1,19})$`)

func AssetPreview(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "default-src 'none'; sandbox")
	ticket := c.Query("access_token")
	c.Request.URL.RawQuery = ""
	c.Request.RequestURI = c.Request.URL.RequestURI()
	r := c.GetHeader("Range")
	if r != "" && !assetPreviewRange.MatchString(r) {
		c.Status(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	grant, err := service.ReadAssetPreviewGrant(ticket)
	if err != nil {
		c.Status(http.StatusNotFound)
		return
	}
	release, ok := middleware.AcquireAssetPreview(c.ClientIP(), grant.Scope, grant.ID)
	if !ok {
		c.Status(http.StatusTooManyRequests)
		return
	}
	defer release()
	resp, media, err := grant.Open(c.Request.Context(), r)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrAssetNotFound):
			c.Status(http.StatusNotFound)
		case errors.Is(err, service.ErrPreviewRange):
			c.Status(http.StatusRequestedRangeNotSatisfiable)
		default:
			c.Status(http.StatusBadGateway)
		}
		return
	}
	defer resp.Body.Close()
	c.Header("Content-Type", media)
	for _, k := range []string{"Content-Length", "Content-Range", "Accept-Ranges"} {
		if v := resp.Header.Get(k); v != "" {
			c.Header(k, v)
		}
	}
	c.Status(resp.StatusCode)
	if c.Request.Method == http.MethodGet {
		_, _ = io.Copy(c.Writer, resp.Body)
	}
}
