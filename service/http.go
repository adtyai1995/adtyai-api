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

// hopByHopResponseHeaders lists RFC 9110 / RFC 7230 hop-by-hop headers that
// must not be forwarded from an upstream response to the downstream client.
var hopByHopResponseHeaders = map[string]struct{}{
	"connection":          {},
	"keep-alive":          {},
	"proxy-authenticate":  {},
	"proxy-authorization": {},
	"te":                  {},
	"trailer":             {},
	"transfer-encoding":   {},
	"upgrade":             {},
}

func isHopByHopResponseHeader(name string) bool {
	_, ok := hopByHopResponseHeaders[strings.ToLower(strings.TrimSpace(name))]
	return ok
}

func connectionListedHeaders(header http.Header) map[string]struct{} {
	if header == nil {
		return nil
	}
	values := header.Values("Connection")
	if len(values) == 0 {
		return nil
	}
	skip := make(map[string]struct{})
	for _, raw := range values {
		for token := range strings.SplitSeq(raw, ",") {
			if name := strings.ToLower(strings.TrimSpace(token)); name != "" {
				skip[name] = struct{}{}
			}
		}
	}
	return skip
}

// ShouldCopyUpstreamHeader checks whether a given upstream response header
// should be copied to the client response. It returns false for Content-Length
// (managed separately), RFC hop-by-hop headers, and X-Oneapi-Request-Id (to
// preserve the local instance ID). When the upstream header is
// X-Oneapi-Request-Id, the value is captured into the Gin context for later
// logging.
func ShouldCopyUpstreamHeader(c *gin.Context, k string, v []string) bool {
	if strings.EqualFold(k, "Content-Length") || isHopByHopResponseHeader(k) {
		return false
	}
	if strings.EqualFold(k, common.RequestIdKey) {
		if c != nil && len(v) > 0 {
			c.Set(common.UpstreamRequestIdKey, v[0])
		}
		return false
	}
	return true
}

func IOCopyBytesGracefully(c *gin.Context, src *http.Response, data []byte) {
	if c == nil || c.Writer == nil {
		return
	}

	body := io.NopCloser(bytes.NewBuffer(data))

	// We shouldn't set the header before we parse the response body, because the parse part may fail.
	// And then we will have to send an error response, but in this case, the header has already been set.
	// So the httpClient will be confused by the response.
	// For example, Postman will report error, and we cannot check the response at all.
	if src != nil {
		connSkip := connectionListedHeaders(src.Header)
		for k, v := range src.Header {
			if len(v) == 0 || !ShouldCopyUpstreamHeader(c, k, v) {
				continue
			}
			if _, listed := connSkip[strings.ToLower(strings.TrimSpace(k))]; listed {
				continue
			}
			c.Writer.Header().Del(k)
			for _, val := range v {
				c.Writer.Header().Add(k, val)
			}
		}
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
