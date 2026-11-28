package controller

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"golang.org/x/net/http/httpguts"
)

func copyTaskMediaResponseHeaders(destination, source http.Header) {
	for _, name := range []string{
		"Content-Type",
		"Content-Length",
		"Content-Range",
		"Accept-Ranges",
		"ETag",
		"Last-Modified",
		"Content-Disposition",
	} {
		for _, value := range source.Values(name) {
			destination.Add(name, value)
		}
	}
}

func setTaskMediaResponseSecurityHeaders(header http.Header) {
	header.Set("Cache-Control", "private, no-store")
	header.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("X-Content-Type-Options", "nosniff")
}

func writeTaskMediaProxyError(c *gin.Context, err error) {
	if c.Writer.Written() {
		logger.LogError(c.Request.Context(), err.Error())
		return
	}
	var proxyErr *taskMediaProxyError
	if !errors.As(err, &proxyErr) {
		proxyErr = &taskMediaProxyError{
			status: http.StatusBadGateway, code: "artifact_upstream_error",
			message: "Failed to fetch artifact content", err: err,
		}
	}
	c.Header("Cache-Control", "private, no-store")
	writeTaskArtifactError(c, proxyErr.status, proxyErr.code, proxyErr.message)
}

func writeVideoDataURL(c *gin.Context, dataURL string) error {
	if len(dataURL) > taskMediaDataURLMaxEncodedBytes {
		return errTaskMediaRequestRejected
	}
	parts := strings.SplitN(dataURL, ",", 2)
	if len(parts) != 2 {
		return fmt.Errorf("invalid data url")
	}

	header := parts[0]
	payload := parts[1]
	if !strings.HasPrefix(header, "data:") || !strings.Contains(header, ";base64") {
		return fmt.Errorf("unsupported data url")
	}

	mimeType := strings.TrimPrefix(header, "data:")
	mimeType = strings.TrimSuffix(mimeType, ";base64")
	if strings.TrimSpace(mimeType) == "" {
		mimeType = "video/mp4"
	}
	if len(mimeType) > 255 || !httpguts.ValidHeaderFieldValue(mimeType) {
		return fmt.Errorf("invalid data url media type")
	}
	mimeType = sanitizeTaskMediaMimeType(mimeType)

	var encoding *base64.Encoding
	var contentLength int64
	for _, candidate := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding} {
		decodedLength, err := io.Copy(io.Discard, base64.NewDecoder(candidate, strings.NewReader(payload)))
		if err == nil {
			encoding = candidate
			contentLength = decodedLength
			break
		}
	}
	if encoding == nil {
		return fmt.Errorf("invalid base64 data")
	}

	c.Writer.Header().Set("Content-Type", mimeType)
	c.Writer.Header().Set("Content-Length", strconv.FormatInt(contentLength, 10))
	setTaskMediaResponseSecurityHeaders(c.Writer.Header())
	c.Writer.WriteHeader(http.StatusOK)
	if c.Request.Method == http.MethodHead {
		return nil
	}
	_, err := io.Copy(c.Writer, base64.NewDecoder(encoding, strings.NewReader(payload)))
	return err
}

type taskMediaJSONPathSegment struct {
	field   string
	index   int
	isIndex bool
}

func parseTaskMediaJSONPath(path string) ([]taskMediaJSONPathSegment, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, fmt.Errorf("empty content path")
	}
	var segments []taskMediaJSONPathSegment
	i := 0
	for i < len(path) {
		switch path[i] {
		case '.':
			if i == 0 || i == len(path)-1 || path[i-1] == '.' {
				return nil, fmt.Errorf("invalid content path")
			}
			i++
		case '[':
			end := strings.IndexByte(path[i+1:], ']')
			if end <= 0 {
				return nil, fmt.Errorf("invalid array index in content path")
			}
			idxStr := path[i+1 : i+1+end]
			idx, err := strconv.Atoi(idxStr)
			if err != nil || idx < 0 {
				return nil, fmt.Errorf("invalid array index in content path")
			}
			segments = append(segments, taskMediaJSONPathSegment{index: idx, isIndex: true})
			i += end + 2
		default:
			start := i
			for i < len(path) && path[i] != '.' && path[i] != '[' && path[i] != ']' {
				i++
			}
			if i == start {
				return nil, fmt.Errorf("invalid content path")
			}
			segments = append(segments, taskMediaJSONPathSegment{field: path[start:i]})
		}
		if len(segments) > 64 {
			return nil, fmt.Errorf("content path too deep")
		}
	}
	if len(segments) == 0 {
		return nil, fmt.Errorf("empty content path")
	}
	return segments, nil
}

func escapeGJSONLiteralKey(key string) string {
	var b strings.Builder
	b.Grow(len(key))
	for i := 0; i < len(key); i++ {
		switch key[i] {
		case '\\', '.', '*', '?', '#', '@', '|', '[', ']', '{', '}', '(', ')', ':', ',', '!', '~':
			b.WriteByte('\\')
		}
		b.WriteByte(key[i])
	}
	return b.String()
}

func extractTaskMediaJSONString(rawJSON []byte, path string) (string, error) {
	if !gjson.ValidBytes(rawJSON) {
		return "", fmt.Errorf("invalid json response")
	}
	segments, err := parseTaskMediaJSONPath(path)
	if err != nil {
		return "", err
	}
	cur := gjson.ParseBytes(rawJSON)
	for _, seg := range segments {
		if seg.isIndex {
			if !cur.IsArray() {
				return "", fmt.Errorf("expected json array at path")
			}
			cur = cur.Get(strconv.Itoa(seg.index))
		} else if cur.IsArray() {
			idx, convErr := strconv.Atoi(seg.field)
			if convErr != nil || idx < 0 {
				return "", fmt.Errorf("expected json object at path")
			}
			cur = cur.Get(strconv.Itoa(idx))
		} else if cur.IsObject() {
			cur = cur.Get(escapeGJSONLiteralKey(seg.field))
		} else {
			return "", fmt.Errorf("path segment not found")
		}
		if !cur.Exists() {
			return "", fmt.Errorf("path not found")
		}
	}
	if cur.Type != gjson.String {
		return "", fmt.Errorf("target value is not a string")
	}
	return cur.String(), nil
}

func sanitizeTaskMediaMimeType(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 255 {
		return "application/octet-stream"
	}
	mediaType, _, err := mime.ParseMediaType(trimmed)
	if err != nil {
		return "application/octet-stream"
	}
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))
	if len(mediaType) > 255 || !httpguts.ValidHeaderFieldValue(mediaType) {
		return "application/octet-stream"
	}
	if strings.HasPrefix(mediaType, "video/") ||
		strings.HasPrefix(mediaType, "audio/") ||
		(strings.HasPrefix(mediaType, "image/") && mediaType != "image/svg+xml") {
		return mediaType
	}
	return "application/octet-stream"
}

func writeJSONExtractedTaskMedia(c *gin.Context, body io.Reader, contentPath, rawMimeType string) error {
	rawJSON, err := io.ReadAll(io.LimitReader(body, taskMediaJSONMaxBytes+1))
	if err != nil {
		return &taskMediaProxyError{
			status: http.StatusBadGateway, code: "artifact_upstream_error",
			message: "Failed to read artifact content", err: err,
		}
	}
	if int64(len(rawJSON)) > taskMediaJSONMaxBytes {
		return &taskMediaProxyError{
			status: http.StatusBadGateway, code: "artifact_upstream_error",
			message: "Artifact content exceeds size limit",
		}
	}
	extracted, err := extractTaskMediaJSONString(rawJSON, contentPath)
	if err != nil {
		return &taskMediaProxyError{
			status: http.StatusBadGateway, code: "artifact_upstream_error",
			message: "Failed to extract artifact content", err: err,
		}
	}
	payload := strings.TrimSpace(extracted)
	mimeCandidate := rawMimeType
	if strings.HasPrefix(payload, "data:") {
		parts := strings.SplitN(payload, ",", 2)
		if len(parts) != 2 || !strings.Contains(parts[0], ";base64") {
			return &taskMediaProxyError{
				status: http.StatusBadGateway, code: "artifact_upstream_error",
				message: "Failed to decode artifact content",
			}
		}
		if strings.TrimSpace(mimeCandidate) == "" {
			header := strings.TrimPrefix(parts[0], "data:")
			if idx := strings.Index(header, ";"); idx >= 0 {
				mimeCandidate = header[:idx]
			} else {
				mimeCandidate = header
			}
		}
		payload = strings.TrimSpace(parts[1])
	}
	if payload == "" {
		return &taskMediaProxyError{
			status: http.StatusBadGateway, code: "artifact_upstream_error",
			message: "Failed to decode artifact content",
		}
	}
	decoded, decodeErr := base64.StdEncoding.DecodeString(payload)
	if decodeErr != nil {
		decoded, decodeErr = base64.RawStdEncoding.DecodeString(payload)
	}
	if decodeErr != nil {
		return &taskMediaProxyError{
			status: http.StatusBadGateway, code: "artifact_upstream_error",
			message: "Failed to decode artifact content", err: decodeErr,
		}
	}
	contentType := sanitizeTaskMediaMimeType(mimeCandidate)
	c.Writer.Header().Set("Content-Type", contentType)
	c.Writer.Header().Set("Content-Length", strconv.Itoa(len(decoded)))
	setTaskMediaResponseSecurityHeaders(c.Writer.Header())
	c.Status(http.StatusOK)
	c.Writer.WriteHeaderNow()
	if c.Request.Method == http.MethodHead {
		return nil
	}
	if _, err := c.Writer.Write(decoded); err != nil {
		logger.LogError(c.Request.Context(), common.LogText("Failed to write task media: %v", err))
	}
	return nil
}
