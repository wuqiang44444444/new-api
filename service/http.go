package service

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"

	"github.com/gin-gonic/gin"
)

func CloseResponseBodyGracefully(httpResponse *http.Response) {
	if httpResponse == nil || httpResponse.Body == nil {
		return
	}
	err := httpResponse.Body.Close()
	if err != nil {
		common.SysError(common.LogText("failed to close response body: %s", err.Error()))
	}
}

// UpstreamResponseHeaderValues returns the values to copy to the client.
// Content-Length is managed separately and the upstream OneAPI request ID is
// captured for logging without overwriting the local response header.
func UpstreamResponseHeaderValues(c *gin.Context, k string, v []string) []string {
	if strings.EqualFold(k, "Content-Length") {
		return nil
	}
	if strings.EqualFold(k, common.RequestIdKey) {
		if c != nil && len(v) > 0 {
			c.Set(common.UpstreamRequestIdKey, v[0])
		}
		return nil
	}
	return filterChannelUpstreamResponseHeader(c, k, v)
}

func IOCopyBytesGracefully(c *gin.Context, src *http.Response, data []byte) {
	if c.Writer == nil {
		return
	}

	originalLength := len(data)
	if src == nil || (src.StatusCode >= http.StatusOK && src.StatusCode < http.StatusMultipleChoices) {
		data = common.ChatCompletionMessageJSON(c, data)
	}
	formattedLength := len(data)
	data = common.FilterResponseUsage(c, data, "usage")
	body := io.NopCloser(bytes.NewBuffer(data))

	// We shouldn't set the header before we parse the response body, because the parse part may fail.
	// And then we will have to send an error response, but in this case, the header has already been set.
	// So the httpClient will be confused by the response.
	// For example, Postman will report error, and we cannot check the response at all.
	if src != nil {
		for k, v := range src.Header {
			if values := UpstreamResponseHeaderValues(c, k, v); len(values) > 0 {
				c.Writer.Header().Set(k, values[0])
			}
		}
	}

	if formattedLength != originalLength || len(data) != formattedLength {
		dropUpstreamBodyValidators(c.Writer.Header())
	}
	// set Content-Length header manually BEFORE calling WriteHeader
	c.Writer.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))

	// Write header with status code (this sends the headers)
	if src != nil {
		c.Writer.WriteHeader(src.StatusCode)
	} else {
		c.Writer.WriteHeader(http.StatusOK)
	}

	_, err := io.Copy(c.Writer, body)
	if err != nil {
		logger.LogError(c, common.LogText("failed to copy response body: %s", err.Error()))
	}
	c.Writer.Flush()
}
