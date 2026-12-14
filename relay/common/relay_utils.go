package common

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"

	"github.com/gin-gonic/gin"
)

type HasImage interface {
	HasImage() bool
}

func GetFullRequestURL(baseURL string, requestURL string, channelType int) string {
	if channelType == constant.ChannelTypeZhipu {
		return constant.ZhipuAPIRoot(baseURL) + strings.TrimPrefix(requestURL, "/v1")
	}
	fullRequestURL := fmt.Sprintf("%s%s", baseURL, requestURL)

	if strings.HasPrefix(baseURL, "https://gateway.ai.cloudflare.com") {
		switch channelType {
		case constant.ChannelTypeOpenAI:
			fullRequestURL = fmt.Sprintf("%s%s", baseURL, strings.TrimPrefix(requestURL, "/v1"))
		case constant.ChannelTypeAzure:
			fullRequestURL = fmt.Sprintf("%s%s", baseURL, strings.TrimPrefix(requestURL, "/openai/deployments"))
		}
	}
	return fullRequestURL
}

func sanitizeMalformedURLForLog(rawURL string) string {
	scheme, afterScheme, ok := strings.Cut(rawURL, "://")
	if !ok {
		if idx := strings.IndexAny(rawURL, "?#"); idx >= 0 {
			if rawURL[idx] == '?' {
				return rawURL[:idx] + "?***"
			}
			return rawURL[:idx] + "#***"
		}
		return "***"
	}
	queryOrFrag := ""
	if idx := strings.IndexAny(afterScheme, "?#"); idx >= 0 {
		if afterScheme[idx] == '?' {
			queryOrFrag = "?***"
		} else {
			queryOrFrag = "#***"
		}
		afterScheme = afterScheme[:idx]
	}
	authority := afterScheme
	rest := ""
	if slash := strings.IndexByte(afterScheme, '/'); slash >= 0 {
		authority = afterScheme[:slash]
		rest = afterScheme[slash:]
	}
	if at := strings.LastIndexByte(authority, '@'); at >= 0 {
		authority = "***@" + authority[at+1:]
	}
	return scheme + "://" + authority + rest + queryOrFrag
}

func SanitizeURLForLog(rawURL string) string {
	if rawURL == "" {
		return rawURL
	}

	parsedURL, err := url.Parse(rawURL)
	if err != nil {
		return sanitizeMalformedURLForLog(rawURL)
	}

	changed := false
	hadUser := parsedURL.User != nil
	if hadUser {
		parsedURL.User = nil
		changed = true
	}

	query := parsedURL.Query()
	if len(query) > 0 {
		queryChanged := false
		for key := range query {
			if isSensitiveURLQueryKey(key) {
				query.Set(key, "***masked***")
				queryChanged = true
			}
		}
		if queryChanged {
			parsedURL.RawQuery = query.Encode()
			changed = true
		}
	}
	if !changed {
		return rawURL
	}

	sanitized := parsedURL.String()
	if hadUser {
		if scheme, after, ok := strings.Cut(sanitized, "://"); ok {
			sanitized = scheme + "://***@" + after
		} else {
			sanitized = "***@" + sanitized
		}
	}
	return sanitized
}

func isSensitiveURLQueryKey(key string) bool {
	normalized := strings.ToLower(strings.TrimSpace(key))
	switch normalized {
	case "key",
		"api_key",
		"api-key",
		"apikey",
		"x-api-key",
		"access_token",
		"refresh_token",
		"id_token",
		"token",
		"authorization",
		"auth",
		"client_secret",
		"secret",
		"password",
		"passwd",
		"signature",
		"sig",
		"awsaccesskeyid",
		"x-amz-credential",
		"x-amz-security-token",
		"x-amz-signature":
		return true
	}
	return strings.Contains(normalized, "key") ||
		strings.Contains(normalized, "token") ||
		strings.Contains(normalized, "secret") ||
		strings.Contains(normalized, "signature")
}

func GetAPIVersion(c *gin.Context) string {
	query := c.Request.URL.Query()
	apiVersion := query.Get("api-version")
	if apiVersion == "" {
		apiVersion = c.GetString("api_version")
	}
	return apiVersion
}

func createTaskError(err error, code string, statusCode int, localError bool) *dto.TaskError {
	return &dto.TaskError{
		Code:       code,
		Message:    err.Error(),
		StatusCode: statusCode,
		LocalError: localError,
		Error:      err,
	}
}

func storeTaskRequest(c *gin.Context, info *RelayInfo, action string, requestObj TaskSubmitReq) {
	info.Action = action
	c.Set("task_request", requestObj)
}
func GetTaskRequest(c *gin.Context) (TaskSubmitReq, error) {
	v, exists := c.Get("task_request")
	if !exists {
		return TaskSubmitReq{}, fmt.Errorf("request not found in context")
	}
	req, ok := v.(TaskSubmitReq)
	if !ok {
		return TaskSubmitReq{}, fmt.Errorf("invalid task request type")
	}
	return req, nil
}

func validatePrompt(prompt string) *dto.TaskError {
	if strings.TrimSpace(prompt) == "" {
		return createTaskError(fmt.Errorf("prompt is required"), "invalid_request", http.StatusBadRequest, true)
	}
	return nil
}

// MaxTaskDurationSeconds caps user-supplied video duration. Duration is used
// as a billing multiplier (OtherRatio "seconds"); an unbounded value could
// overflow quota calculation into a negative charge.
const MaxTaskDurationSeconds = constant.MaxTaskDurationSeconds

func validateTaskDurationBounds(req TaskSubmitReq) *dto.TaskError {
	if secondsStr := strings.TrimSpace(req.Seconds); secondsStr != "" {
		seconds, err := strconv.Atoi(secondsStr)
		if err != nil || seconds <= 0 || seconds > MaxTaskDurationSeconds {
			return createTaskError(fmt.Errorf("seconds must be between 1 and %d", MaxTaskDurationSeconds), "invalid_seconds", http.StatusBadRequest, true)
		}
	}
	if req.Duration < 0 || req.Duration > MaxTaskDurationSeconds {
		return createTaskError(fmt.Errorf("seconds must be between 1 and %d", MaxTaskDurationSeconds), "invalid_seconds", http.StatusBadRequest, true)
	}
	return nil
}

func validateMultipartTaskRequest(c *gin.Context, info *RelayInfo, action string) (TaskSubmitReq, error) {
	var req TaskSubmitReq
	form, err := common.ParseMultipartFormReusable(c)
	if err != nil {
		return req, err
	}
	defer func() {
		_ = form.RemoveAll()
	}()

	keys := make([]string, 0, len(form.Value))
	for k := range form.Value {
		keys = append(keys, k)
	}
	if err := common.ValidateFormFieldKeys(keys); err != nil {
		return req, err
	}

	singleValue := func(name string) (string, error) {
		vals := form.Value[name]
		if len(vals) > 1 {
			return "", fmt.Errorf("duplicate multipart field %q", name)
		}
		if len(vals) == 0 {
			return "", nil
		}
		return vals[0], nil
	}

	req = TaskSubmitReq{
		Metadata: make(map[string]any),
	}
	for _, dst := range []struct {
		name string
		ptr  *string
	}{
		{"prompt", &req.Prompt},
		{"model", &req.Model},
		{"mode", &req.Mode},
		{"image", &req.Image},
		{"size", &req.Size},
		{"input_reference", &req.InputReference},
	} {
		val, err := singleValue(dst.name)
		if err != nil {
			return req, err
		}
		*dst.ptr = val
	}

	secondsRaw, err := singleValue("seconds")
	if err != nil {
		return req, err
	}
	if secondsStr := strings.TrimSpace(secondsRaw); secondsStr != "" {
		seconds, err := strconv.Atoi(secondsStr)
		if err != nil || seconds <= 0 || seconds > MaxTaskDurationSeconds {
			return req, fmt.Errorf("seconds must be between 1 and %d", MaxTaskDurationSeconds)
		}
		req.Seconds = secondsStr
		req.Duration = seconds
	}
	durationRaw, err := singleValue("duration")
	if err != nil {
		return req, err
	}
	if durationStr := strings.TrimSpace(durationRaw); durationStr != "" {
		duration, err := strconv.Atoi(durationStr)
		if err != nil || duration <= 0 || duration > MaxTaskDurationSeconds {
			return req, fmt.Errorf("duration must be between 1 and %d", MaxTaskDurationSeconds)
		}
		if duration > req.Duration {
			req.Duration = duration
		}
	}

	if images := form.Value["images"]; len(images) > 0 {
		req.Images = append([]string(nil), images...)
	}

	for key, values := range form.Value {
		if len(values) > 0 && !isKnownTaskField(key) {
			if len(values) > 1 {
				return req, fmt.Errorf("duplicate multipart field %q", key)
			}
			if intVal, err := strconv.Atoi(values[0]); err == nil {
				req.Metadata[key] = intVal
			} else if floatVal, err := strconv.ParseFloat(values[0], 64); err == nil && !math.IsNaN(floatVal) && !math.IsInf(floatVal, 0) {
				req.Metadata[key] = floatVal
			} else {
				req.Metadata[key] = values[0]
			}
		}
	}
	return req, nil
}

func isKnownTaskField(field string) bool {
	knownFields := map[string]bool{
		"prompt":          true,
		"model":           true,
		"mode":            true,
		"image":           true,
		"images":          true,
		"size":            true,
		"duration":        true,
		"seconds":         true,
		"input_reference": true, // Sora 特有字段
	}
	return knownFields[field]
}

func ValidateBasicTaskRequest(c *gin.Context, info *RelayInfo, action string) *dto.TaskError {
	var err error
	var req TaskSubmitReq
	if common.NormalizedContentMediaType(c.GetHeader("Content-Type")) == gin.MIMEMultipartPOSTForm {
		req, err = validateMultipartTaskRequest(c, info, action)
		if err != nil {
			return createTaskError(err, "invalid_multipart_form", http.StatusBadRequest, true)
		}
	} else {
		// 为了metadata字段的兼容性，统一UnmarshalBodyReusable
		if err := common.UnmarshalBodyReusable(c, &req); err != nil {
			return createTaskError(err, "invalid_request", http.StatusBadRequest, true)
		}
		var rawDuration struct {
			Duration json.RawMessage `json:"duration"`
		}
		if err := common.UnmarshalBodyReusable(c, &rawDuration); err == nil {
			trimmed := bytes.TrimSpace(rawDuration.Duration)
			if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
				var durationInt int
				if err := common.Unmarshal(trimmed, &durationInt); err == nil {
					if durationInt <= 0 || durationInt > MaxTaskDurationSeconds {
						return createTaskError(fmt.Errorf("duration must be between 1 and %d", MaxTaskDurationSeconds), "invalid_seconds", http.StatusBadRequest, true)
					}
				} else {
					var durationStr string
					if err := common.Unmarshal(trimmed, &durationStr); err != nil {
						return createTaskError(fmt.Errorf("duration must be between 1 and %d", MaxTaskDurationSeconds), "invalid_seconds", http.StatusBadRequest, true)
					}
					if s := strings.TrimSpace(durationStr); s != "" {
						parsed, parseErr := strconv.Atoi(s)
						if parseErr != nil || parsed <= 0 || parsed > MaxTaskDurationSeconds {
							return createTaskError(fmt.Errorf("duration must be between 1 and %d", MaxTaskDurationSeconds), "invalid_seconds", http.StatusBadRequest, true)
						}
					}
				}
			}
		}
	}

	if taskErr := validatePrompt(req.Prompt); taskErr != nil {
		return taskErr
	}

	if taskErr := validateTaskDurationBounds(req); taskErr != nil {
		return taskErr
	}

	if len(req.Images) == 0 && strings.TrimSpace(req.Image) != "" {
		// 兼容单图上传
		req.Images = []string{req.Image}
	}

	storeTaskRequest(c, info, action, req)
	return nil
}
