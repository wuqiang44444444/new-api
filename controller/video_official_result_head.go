package controller

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// Official URLs are signed for GET. Resolve HEAD metadata with a bounded range
// GET without sending client credentials or following a second destination.
func serveOfficialVideoResultHead(c *gin.Context, raw string) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	client := service.GetSSRFProtectedHTTPClient()
	if err != nil || client == nil || service.ValidateSSRFProtectedFetchURL(raw) != nil {
		modelArkVideoError(c, http.StatusBadGateway, "video_delivery_unavailable", "Unable to read video metadata")
		return
	}
	req.Header.Set("Range", "bytes=0-0")
	req.Header.Set("Accept-Encoding", "identity")
	probe := http.Client{Transport: client.Transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := probe.Do(req)
	if err != nil {
		modelArkVideoError(c, http.StatusBadGateway, "video_delivery_unavailable", "Unable to read video metadata")
		return
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK, http.StatusPartialContent:
		copySafeVideoContentHeaders(c.Writer.Header(), resp.Header)
		if resp.StatusCode == http.StatusPartialContent {
			c.Writer.Header().Del("Content-Range")
			c.Writer.Header().Del("Content-Length")
			total, ok := strings.CutPrefix(resp.Header.Get("Content-Range"), "bytes 0-0/")
			if n, err := strconv.ParseInt(total, 10, 64); ok && err == nil && n > 0 {
				c.Header("Content-Length", strconv.FormatInt(n, 10))
			}
		}
		c.Status(http.StatusOK)
	case http.StatusForbidden, http.StatusNotFound, http.StatusGone:
		modelArkVideoError(c, http.StatusGone, "video_delivery_unavailable", "Video delivery is unavailable")
	default:
		modelArkVideoError(c, http.StatusBadGateway, "video_delivery_unavailable", "Unable to read video metadata")
	}
}
