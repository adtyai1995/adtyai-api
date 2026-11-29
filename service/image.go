package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/constant"
)

func normalizeImageContentType(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if mediaType, _, err := mime.ParseMediaType(trimmed); err == nil {
		return strings.ToLower(strings.TrimSpace(mediaType))
	}
	if before, _, ok := strings.Cut(trimmed, ";"); ok {
		trimmed = before
	}
	return strings.ToLower(strings.TrimSpace(trimmed))
}

// return image.Config, format, clean base64 string, error
func DecodeBase64ImageData(base64String string) (image.Config, string, string, error) {
	// 去除base64数据的URL前缀（如果有）
	if idx := strings.Index(base64String, ","); idx != -1 {
		base64String = base64String[idx+1:]
	}

	if len(base64String) == 0 {
		return image.Config{}, "", "", errors.New("base64 string is empty")
	}

	// 将base64字符串解码为字节切片
	decodedData, err := base64.StdEncoding.DecodeString(base64String)
	if err != nil {
		return image.Config{}, "", "", fmt.Errorf("failed to decode base64 string: %s", err.Error())
	}

	config, format, err := decodeImageConfig(decodedData)
	return config, format, base64String, err
}

func DecodeBase64FileData(base64String string) (string, string, error) {
	var mimeType string
	var idx int
	idx = strings.Index(base64String, ",")
	if idx == -1 {
		_, file_type, base64, err := DecodeBase64ImageData(base64String)
		return "image/" + file_type, base64, err
	}
	mimeType = base64String[:idx]
	base64String = base64String[idx+1:]
	idx = strings.Index(mimeType, ";")
	if idx == -1 {
		_, file_type, base64, err := DecodeBase64ImageData(base64String)
		return "image/" + file_type, base64, err
	}
	mimeType = mimeType[:idx]
	idx = strings.Index(mimeType, ":")
	if idx == -1 {
		_, file_type, base64, err := DecodeBase64ImageData(base64String)
		return "image/" + file_type, base64, err
	}
	mimeType = mimeType[idx+1:]
	return mimeType, base64String, nil
}

// GetImageFromUrl 获取图片的类型和base64编码的数据
func GetImageFromUrl(url string) (mimeType string, data string, err error) {
	return GetImageFromUrlWithContext(context.Background(), url)
}

// GetImageFromUrlWithContext 获取图片的类型和base64编码的数据并透传请求上下文
func GetImageFromUrlWithContext(ctx context.Context, url string) (mimeType string, data string, err error) {
	resp, err := DoDownloadRequestWithContext(ctx, url)
	if err != nil {
		return "", "", fmt.Errorf("failed to download image: %w", sanitizeOutboundError(err))
	}
	defer resp.Body.Close()

	// Check HTTP status code
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("failed to download image: HTTP %d", resp.StatusCode)
	}

	contentType := normalizeImageContentType(resp.Header.Get("Content-Type"))
	if contentType != "application/octet-stream" && !strings.HasPrefix(contentType, "image/") {
		return "", "", fmt.Errorf("invalid content type: %s, required image/*", resp.Header.Get("Content-Type"))
	}
	maxImageSize := int64(constant.MaxFileDownloadMB) * 1024 * 1024
	if maxImageSize <= 0 {
		maxImageSize = 20 * 1024 * 1024
	}

	// Check Content-Length if available
	if resp.ContentLength > maxImageSize {
		return "", "", fmt.Errorf("image size %d exceeds maximum allowed size of %d bytes", resp.ContentLength, maxImageSize)
	}

	// Read up to maxImageSize+1 bytes so an exact maxImageSize image is accepted
	// while anything strictly larger is rejected.
	limitReader := io.LimitReader(resp.Body, maxImageSize+1)
	buffer := &bytes.Buffer{}

	written, err := io.Copy(buffer, limitReader)
	if err != nil {
		return "", "", fmt.Errorf("failed to read image data: %w", err)
	}
	if written > maxImageSize {
		return "", "", fmt.Errorf("image size exceeds maximum allowed size of %d bytes", maxImageSize)
	}

	rawBytes := buffer.Bytes()
	mimeType = contentType

	// Handle application/octet-stream type by sniffing raw bytes directly
	// without allocating an intermediate base64 decode copy.
	if mimeType == "application/octet-stream" {
		_, format, err := decodeImageConfig(rawBytes)
		if err != nil {
			return "", "", err
		}
		mimeType = "image/" + format
	}

	data = base64.StdEncoding.EncodeToString(rawBytes)
	return mimeType, data, nil
}
