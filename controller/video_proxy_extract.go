package controller

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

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

// taskMediaBase64Content seeks in encoded quartets so Range output stays
// streaming and does not allocate another full decoded copy of an artifact.
type taskMediaBase64Content struct {
	payload  []byte
	encoding *base64.Encoding
	size     int64
	offset   int64
	decoder  io.Reader
}

func (content *taskMediaBase64Content) Read(p []byte) (int, error) {
	if content.offset >= content.size {
		return 0, io.EOF
	}
	if content.decoder == nil {
		encodedOffset := content.offset / 3 * 4
		content.decoder = base64.NewDecoder(content.encoding, bytes.NewReader(content.payload[encodedOffset:]))
		if _, err := io.CopyN(io.Discard, content.decoder, content.offset%3); err != nil {
			return 0, err
		}
	}
	n, err := content.decoder.Read(p)
	content.offset += int64(n)
	return n, err
}

func (content *taskMediaBase64Content) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		offset += content.offset
	case io.SeekEnd:
		offset += content.size
	default:
		return content.offset, fmt.Errorf("invalid artifact seek mode")
	}
	if offset < 0 || offset > content.size {
		return content.offset, fmt.Errorf("invalid artifact seek offset")
	}
	content.offset, content.decoder = offset, nil
	return offset, nil
}

func serveDecodedTaskMedia(c *gin.Context, payload []byte, encoding *base64.Encoding, mimeType string) error {
	// Removing the permitted line breaks preserves direct quartet addressing.
	if bytes.IndexByte(payload, '\r') >= 0 {
		payload = bytes.ReplaceAll(payload, []byte("\r"), nil)
	}
	if bytes.IndexByte(payload, '\n') >= 0 {
		payload = bytes.ReplaceAll(payload, []byte("\n"), nil)
	}
	size, err := io.Copy(io.Discard, base64.NewDecoder(encoding, bytes.NewReader(payload)))
	if err != nil {
		return fmt.Errorf("invalid base64 data: %w", err)
	}
	c.Writer.Header().Set("Content-Type", mimeType)
	setTaskMediaResponseSecurityHeaders(c.Writer.Header())
	http.ServeContent(c.Writer, c.Request, "artifact", time.Time{}, &taskMediaBase64Content{payload: payload, encoding: encoding, size: size})
	return nil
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

func selectBase64Encoding(payload []byte) *base64.Encoding {
	hasPadding := false
	dataLen := 0
	for _, b := range payload {
		if b == '\r' || b == '\n' {
			continue
		}
		if b == '=' {
			hasPadding = true
		}
		dataLen++
	}
	if hasPadding || dataLen%4 == 0 {
		return base64.StdEncoding
	}
	return base64.RawStdEncoding
}

func writeVideoDataURL(c *gin.Context, dataURL string) error {
	if len(dataURL) > taskMediaDataURLMaxEncodedBytes {
		return errTaskMediaRequestRejected
	}
	header, payload, ok := strings.Cut(dataURL, ",")
	if !ok {
		return fmt.Errorf("invalid data url")
	}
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

	encoding := selectBase64Encoding(common.StringToByteSlice(payload))
	return serveDecodedTaskMedia(c, common.StringToByteSlice(payload), encoding, mimeType)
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

func extractTaskMediaJSONStringBytes(rawJSON []byte, path string) ([]byte, error) {
	if !gjson.ValidBytes(rawJSON) {
		return nil, fmt.Errorf("invalid json response")
	}
	segments, err := parseTaskMediaJSONPath(path)
	if err != nil {
		return nil, err
	}
	curBytes := bytes.TrimSpace(rawJSON)
	var res gjson.Result
	for _, seg := range segments {
		isArray := len(curBytes) > 0 && curBytes[0] == '['
		isObject := len(curBytes) > 0 && curBytes[0] == '{'
		if seg.isIndex {
			if !isArray {
				return nil, fmt.Errorf("expected json array at path")
			}
			res = gjson.GetBytes(curBytes, strconv.Itoa(seg.index))
		} else if isArray {
			idx, convErr := strconv.Atoi(seg.field)
			if convErr != nil || idx < 0 {
				return nil, fmt.Errorf("expected json object at path")
			}
			res = gjson.GetBytes(curBytes, strconv.Itoa(idx))
		} else if isObject {
			res = gjson.GetBytes(curBytes, escapeGJSONLiteralKey(seg.field))
		} else {
			return nil, fmt.Errorf("path segment not found")
		}
		if !res.Exists() {
			return nil, fmt.Errorf("path not found")
		}
		if res.Index >= 0 && len(res.Raw) > 0 && res.Index+len(res.Raw) <= len(curBytes) {
			curBytes = bytes.TrimSpace(curBytes[res.Index : res.Index+len(res.Raw)])
		} else {
			curBytes = bytes.TrimSpace(common.StringToByteSlice(res.Raw))
		}
	}
	if res.Type != gjson.String {
		return nil, fmt.Errorf("target value is not a string")
	}
	if len(curBytes) >= 2 && curBytes[0] == '"' && curBytes[len(curBytes)-1] == '"' {
		inner := curBytes[1 : len(curBytes)-1]
		if !bytes.ContainsRune(inner, '\\') {
			return inner, nil
		}
	}
	return []byte(res.Str), nil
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
	extracted, err := extractTaskMediaJSONStringBytes(rawJSON, contentPath)
	if err != nil {
		return &taskMediaProxyError{
			status: http.StatusBadGateway, code: "artifact_upstream_error",
			message: "Failed to extract artifact content", err: err,
		}
	}
	payload := bytes.TrimSpace(extracted)
	mimeCandidate := rawMimeType
	if bytes.HasPrefix(payload, []byte("data:")) {
		headerBytes, rest, found := bytes.Cut(payload, []byte(","))
		if !found || !bytes.Contains(headerBytes, []byte(";base64")) {
			return &taskMediaProxyError{
				status: http.StatusBadGateway, code: "artifact_upstream_error",
				message: "Failed to decode artifact content",
			}
		}
		if strings.TrimSpace(mimeCandidate) == "" {
			header := strings.TrimPrefix(string(headerBytes), "data:")
			if mediaType, _, hasSemi := strings.Cut(header, ";"); hasSemi {
				mimeCandidate = mediaType
			} else {
				mimeCandidate = header
			}
		}
		payload = bytes.TrimSpace(rest)
	}
	if len(payload) == 0 {
		return &taskMediaProxyError{
			status: http.StatusBadGateway, code: "artifact_upstream_error",
			message: "Failed to decode artifact content",
		}
	}
	encoding := selectBase64Encoding(payload)
	contentType := sanitizeTaskMediaMimeType(mimeCandidate)
	if err := serveDecodedTaskMedia(c, payload, encoding, contentType); err != nil {
		return &taskMediaProxyError{
			status: http.StatusBadGateway, code: "artifact_upstream_error",
			message: "Failed to decode artifact content", err: err,
		}
	}
	return nil
}
