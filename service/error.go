package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
)

func MidjourneyErrorWrapper(code int, desc string) *taskdto.MidjourneyResponse {
	return &taskdto.MidjourneyResponse{
		Code:        code,
		Description: desc,
	}
}

func MidjourneyErrorWithStatusCodeWrapper(code int, desc string, statusCode int) *taskdto.MidjourneyResponseWithStatusCode {
	return &taskdto.MidjourneyResponseWithStatusCode{
		StatusCode: statusCode,
		Response:   *MidjourneyErrorWrapper(code, desc),
	}
}

// Keep the balance signal from otherwise discarded error bodies without
// retaining provider text in client errors.
type upstreamBalanceFailure struct{ error }

func RelayErrorHandler(ctx context.Context, resp *http.Response, showBodyWhenFail bool) (newApiErr *types.NewAPIError) {
	defer CloseResponseBodyGracefully(resp)
	newApiErr = types.InitOpenAIError(types.ErrorCodeBadResponseStatusCode, resp.StatusCode)

	const maxUpstreamErrorBodyBytes = 1 << 20
	responseBody, err := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamErrorBodyBytes))
	if err != nil {
		return
	}
	var errResponse dto.GeneralErrorResponse
	responseBodyText := string(responseBody)
	responseBodyPreview := common.LocalLogPreview(responseBodyText)
	buildErrWithBody := func(message string) error {
		if message == "" {
			return fmt.Errorf("bad response status code %d, body: %s", resp.StatusCode, responseBodyText)
		}
		return fmt.Errorf("bad response status code %d, message: %s, body: %s", resp.StatusCode, message, responseBodyText)
	}

	err = common.Unmarshal(responseBody, &errResponse)
	if err != nil {
		if showBodyWhenFail {
			newApiErr.Err = buildErrWithBody("")
		} else {
			logger.LogError(ctx, common.LogText("bad response status code %d, body: %s", resp.StatusCode, responseBodyPreview))
			newApiErr.Err = fmt.Errorf("bad response status code %d", resp.StatusCode)
			if upstreamBalanceInsufficient("", responseBodyText) {
				newApiErr.Err = upstreamBalanceFailure{newApiErr.Err}
			}
		}
		return
	}

	if common.GetJsonType(errResponse.Error) == "object" {
		// General format error (OpenAI, Anthropic, Gemini, etc.)
		oaiError := errResponse.TryToOpenAIError()
		var provider struct {
			Status string `json:"status"`
		}
		if common.Unmarshal(errResponse.Error, &provider) == nil && provider.Status != "" {
			if oaiError == nil {
				oaiError = &types.OpenAIError{}
			}
			if oaiError.Type == "" {
				oaiError.Type = provider.Status
			}
		}
		if oaiError != nil {
			if oaiError.Message == "" {
				oaiError.Message = errResponse.ToMessage()
			}
			newApiErr = types.WithOpenAIError(*oaiError, resp.StatusCode)
			if showBodyWhenFail {
				newApiErr.Err = buildErrWithBody(newApiErr.Error())
			}
			return
		}
	}
	message := errResponse.ToMessage()
	if message == "" {
		// The body parsed as JSON but carried no usable error message; log the
		// raw body so the upstream failure remains diagnosable.
		logger.LogError(ctx, common.LogText("bad response status code %d with empty error message, body: %s", resp.StatusCode, responseBodyPreview))
	}
	newApiErr = types.NewOpenAIError(errors.New(message), types.ErrorCodeBadResponseStatusCode, resp.StatusCode)
	if showBodyWhenFail {
		newApiErr.Err = buildErrWithBody(newApiErr.Error())
	}
	return
}

func ResetStatusCode(newApiErr *types.NewAPIError, statusCodeMappingStr string) {
	if newApiErr == nil {
		return
	}
	if statusCodeMappingStr == "" || statusCodeMappingStr == "{}" {
		return
	}
	statusCodeMapping := make(map[string]any)
	err := common.Unmarshal([]byte(statusCodeMappingStr), &statusCodeMapping)
	if err != nil {
		return
	}
	if newApiErr.StatusCode == http.StatusOK {
		return
	}
	codeStr := strconv.Itoa(newApiErr.StatusCode)
	if value, ok := statusCodeMapping[codeStr]; ok {
		intCode, ok := parseStatusCodeMappingValue(value)
		if !ok {
			return
		}
		if newApiErr.OriginalStatusCode == 0 {
			newApiErr.OriginalStatusCode = newApiErr.StatusCode
		}
		newApiErr.StatusCode = intCode
	}
}

func isValidHTTPStatusCode(statusCode int) bool {
	return statusCode >= 100 && statusCode <= 599
}

// ValidateStatusCodeMapping verifies that a channel's status_code_mapping is
// empty or a JSON object mapping valid HTTP status codes ([100, 599]) to valid
// HTTP status codes ([100, 599]).
func ValidateStatusCodeMapping(statusCodeMappingStr string) error {
	trimmed := strings.TrimSpace(statusCodeMappingStr)
	if trimmed == "" {
		return nil
	}
	if !strings.HasPrefix(trimmed, "{") {
		return common.NewMessage("Status code mapping must use valid HTTP status codes")
	}
	mapping := make(map[string]any)
	if err := common.Unmarshal([]byte(trimmed), &mapping); err != nil {
		return common.NewMessage("Status code mapping must use valid HTTP status codes")
	}
	for k, v := range mapping {
		srcCode, err := strconv.Atoi(k)
		if err != nil || strconv.Itoa(srcCode) != k || !isValidHTTPStatusCode(srcCode) {
			return common.NewMessage("Status code mapping must use valid HTTP status codes")
		}
		if _, ok := parseStatusCodeMappingValue(v); !ok {
			return common.NewMessage("Status code mapping must use valid HTTP status codes")
		}
	}
	return nil
}

func parseStatusCodeMappingValue(value any) (int, bool) {
	var statusCode int
	switch v := value.(type) {
	case string:
		if v == "" {
			return 0, false
		}
		parsed, err := strconv.Atoi(v)
		if err != nil || strconv.Itoa(parsed) != v {
			return 0, false
		}
		statusCode = parsed
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v != math.Trunc(v) {
			return 0, false
		}
		statusCode = int(v)
	case int:
		statusCode = v
	case json.Number:
		parsed, err := strconv.Atoi(v.String())
		if err != nil {
			return 0, false
		}
		statusCode = parsed
	default:
		return 0, false
	}
	if !isValidHTTPStatusCode(statusCode) {
		return 0, false
	}
	return statusCode, true
}

func TaskErrorWrapperLocal(err error, code string, statusCode int) *taskdto.TaskError {
	openaiErr := TaskErrorWrapper(err, code, statusCode)
	openaiErr.LocalError = true
	return openaiErr
}

// TaskErrorWrapper masks the upstream addresses of the task channel in network
// errors; see common.MaskSensitiveInfo.
func TaskErrorWrapper(err error, code string, statusCode int, upstreamURLs ...string) *taskdto.TaskError {
	text := common.MaskSensitiveInfo(err.Error(), upstreamURLs...)
	lowerText := strings.ToLower(text)
	if strings.Contains(lowerText, "post") || strings.Contains(lowerText, "dial") || strings.Contains(lowerText, "http") {
		common.SysLog(common.LogText("error: %s", text))
	}
	//避免暴露内部错误
	taskError := &taskdto.TaskError{
		Code:       code,
		Message:    text,
		StatusCode: statusCode,
		Error:      err,
	}

	return taskError
}

// TaskErrorFromAPIError 将 PreConsumeBilling 返回的 NewAPIError 转换为 TaskError。
func TaskErrorFromAPIError(apiErr *types.NewAPIError) *taskdto.TaskError {
	if apiErr == nil {
		return nil
	}
	return &taskdto.TaskError{
		Code:       string(apiErr.GetErrorCode()),
		Message:    apiErr.Error(),
		StatusCode: apiErr.StatusCode,
		LocalError: true,
		NoRetry:    true,
		Error:      apiErr.Err,
	}
}
