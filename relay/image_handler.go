package relay

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"

	"github.com/gin-gonic/gin"
)

// outboundImageCounter is an image adaptor whose upstream body carries the
// image count in a provider-specific member or applies a provider default when
// that member is omitted (for example Imagen's default sampleCount=4).
type outboundImageCounter interface {
	OutboundImageCount(body []byte) (*uint, error)
}

func ImageHelper(c *gin.Context, info *relaycommon.RelayInfo) (newAPIError *types.NewAPIError) {
	defer func() {
		if c != nil && c.Request != nil && c.Request.MultipartForm != nil {
			_ = c.Request.MultipartForm.RemoveAll()
			c.Request.MultipartForm = nil
		}
	}()
	info.InitChannelMeta(c)
	info.BillingImageCount = nil
	info.ImageRequestCount = 0

	imageReq, ok := info.Request.(*dto.ImageRequest)
	if !ok {
		return types.NewErrorWithStatusCode(fmt.Errorf("invalid request type, expected dto.ImageRequest, got %T", info.Request), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}

	request, err := common.DeepCopy(imageReq)
	if err != nil {
		return types.NewError(fmt.Errorf("failed to copy request to ImageRequest: %w", err), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}

	err = helper.ModelMappedHelper(c, info, request)
	if err != nil {
		return types.NewError(err, types.ErrorCodeChannelModelMappedError, types.ErrOptionWithSkipRetry())
	}

	adaptor := GetAdaptor(info.ApiType)
	if adaptor == nil {
		return types.NewError(fmt.Errorf("invalid api type: %d", info.ApiType), types.ErrorCodeInvalidApiType, types.ErrOptionWithSkipRetry())
	}
	adaptor.Init(info)
	imageCount, err := request.ImageCount(false)
	if err != nil {
		return types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}

	var requestBody io.Reader
	var jsonData []byte
	paramOverrideApplied := false

	// Enforce multipart image-count fields (batch_size, parameters.n, sampleCount,
	// input.num_outputs, num_outputs) across BOTH pass-through and non-pass-through
	// image requests so adaptors that forward multipart fields into an io.Reader
	// body cannot bypass billing count validation.
	if c != nil && c.Request != nil && common.NormalizedContentMediaType(c.Request.Header.Get("Content-Type")) == gin.MIMEMultipartPOSTForm {
		if len(c.Request.PostForm) > 0 {
			var formErr error
			imageCount, formErr = resolveMultipartImageCount(c.Request.PostForm, imageCount)
			if formErr != nil {
				return types.NewErrorWithStatusCode(formErr, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
			}
		}
	}

	if model_setting.GetGlobalSettings().PassThroughRequestEnabled || info.ChannelSetting.PassThroughBodyEnabled {
		storage, err := common.GetBodyStorage(c)
		if err != nil {
			return types.NewErrorWithStatusCode(err, types.ErrorCodeReadRequestBodyFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		if common.NormalizedContentMediaType(c.Request.Header.Get("Content-Type")) == gin.MIMEMultipartPOSTForm {
			requestBody = common.NewReplayableBodyReader(storage)
		} else {
			jsonData, err = storage.Bytes()
			if err != nil {
				return types.NewErrorWithStatusCode(err, types.ErrorCodeReadRequestBodyFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
			}
		}
	} else {
		convertedRequest, err := adaptor.ConvertImageRequest(c, info, *request)
		if err != nil {
			// An adaptor that already classified its rejection (status code
			// and retry policy) keeps that classification instead of being
			// downgraded to a retryable conversion failure.
			var apiErr *types.NewAPIError
			if errors.As(err, &apiErr) {
				return apiErr
			}
			return newConvertRequestFailedError(c, info, err)
		}
		relaycommon.AppendRequestConversionFromRequest(info, convertedRequest)

		switch convertedBody := convertedRequest.(type) {
		case io.Reader:
			requestBody = convertedBody
		default:
			jsonData, err = common.Marshal(convertedRequest)
			if err != nil {
				return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
			}

			// apply param override
			if len(info.ParamOverride) > 0 {
				paramOverrideApplied = true
				jsonData, err = relaycommon.ApplyParamOverrideWithRelayInfo(jsonData, info)
				if err != nil {
					return newAPIErrorFromParamOverride(err)
				}
			}

		}
	}
	clientRequestedCount := imageCount
	if jsonData != nil {
		// This is a different trust boundary from ingress: channel overrides
		// and pass-through bodies can change the quantity actually submitted.
		imageCount, err = resolveOutboundImageCount(jsonData, imageCount)
		if err != nil {
			return types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		if counter, ok := adaptor.(outboundImageCounter); ok {
			adaptorCount, countErr := counter.OutboundImageCount(jsonData)
			if countErr != nil {
				return types.NewErrorWithStatusCode(fmt.Errorf("invalid image billing parameters: %w", countErr), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
			}
			if adaptorCount != nil {
				validatedCount, countErr := (&dto.ImageRequest{N: adaptorCount}).ImageCount(false)
				if countErr != nil {
					return types.NewErrorWithStatusCode(countErr, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
				}
				if validatedCount > imageCount {
					imageCount = validatedCount
				}
			}
		}
		if paramOverrideApplied && imageCount > clientRequestedCount {
			return types.NewErrorWithStatusCode(
				errors.New("channel param override cannot increase billable image count"),
				types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry(),
			)
		}
		logger.LogDebug(c, "image request body: %s", jsonData)
		body, closer, err := relaycommon.NewOutboundJSONBody(jsonData)
		if err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		defer closer.Close()
		requestBody = body
	}
	if billingErr := service.PrepareImageBillingForRequest(c, info, imageCount); billingErr != nil {
		return billingErr
	}
	info.UpdateImageCount(int64(imageCount))

	statusCodeMappingStr := c.GetString("status_code_mapping")

	resp, err := adaptor.DoRequest(c, info, requestBody)
	if err != nil {
		var apiErr *types.NewAPIError
		if errors.As(err, &apiErr) {
			return apiErr
		}
		return types.NewOpenAIError(err, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
	}
	var httpResp *http.Response
	if resp != nil {
		var ok bool
		httpResp, ok = resp.(*http.Response)
		if !ok {
			return types.NewOpenAIError(fmt.Errorf("unexpected response type %T", resp), types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
		}
		if httpResp != nil {
			if httpResp.StatusCode != http.StatusOK {
				newAPIError = service.RelayErrorHandler(c.Request.Context(), httpResp, false)
				// reset status code 重置状态码
				service.ResetStatusCode(newAPIError, statusCodeMappingStr)
				return newAPIError
			}
			info.IsStream = info.IsStream || strings.HasPrefix(strings.ToLower(httpResp.Header.Get("Content-Type")), "text/event-stream")
		}
	}

	usage, newAPIError := adaptor.DoResponse(c, httpResp, info)
	info.MarkTrafficResponse()
	if newAPIError != nil {
		// reset status code 重置状态码
		service.ResetStatusCode(newAPIError, statusCodeMappingStr)
		return newAPIError
	}

	// The log content shows the settled count: the count the handler derived
	// from the upstream response when it did, otherwise the reserved quantity.
	imageN := info.RequestedImageCount()
	if info.BillingImageCount != nil {
		imageN = *info.BillingImageCount
	} else if count, ok := info.PriceData.OtherRatios()["n"]; ok && info.PriceData.UsePrice && count >= 1 && count <= dto.MaxImageN {
		rounded, clamp := common.QuotaRoundChecked(count)
		if clamp != nil && info.QuotaClamp == nil {
			info.QuotaClamp = clamp
		}
		imageN = rounded
	}

	usageDto, ok := usage.(*dto.Usage)
	if !ok || usageDto == nil {
		return types.NewError(fmt.Errorf("unexpected usage type %T", usage), types.ErrorCodeBadResponseBody)
	}
	if usageDto.PromptTokens <= 0 {
		usageDto.PromptTokens = 1
	}
	if usageDto.CompletionTokens < 0 {
		usageDto.CompletionTokens = 0
	}
	if usageDto.TotalTokens <= 0 {
		usageDto.TotalTokens = max(1, usageDto.PromptTokens+usageDto.CompletionTokens)
	}

	quality := request.Quality
	if quality == "" {
		quality = "standard"
	}

	var logContent []*common.Message

	if len(request.Size) > 0 {
		logContent = append(logContent, common.NewMessage("Size {{size}}", map[string]any{"size": request.Size}))
	}
	if len(quality) > 0 {
		logContent = append(logContent, common.NewMessage("Quality {{quality}}", map[string]any{"quality": quality}))
	}
	if imageN > 0 {
		logContent = append(logContent, common.NewMessage("Image count {{count}}", map[string]any{"count": imageN}))
	}

	if err := service.PostTextConsumeQuota(c, info, usageDto, logContent); err != nil {
		return types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
	}
	return nil
}

func parseOutboundImageCountField(field string, raw json.RawMessage, allowZero bool) (int, bool, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, false, nil
	}
	var value int64
	if err := common.Unmarshal(trimmed, &value); err != nil {
		return 0, false, fmt.Errorf("%s must be an integer between 1 and %d", field, dto.MaxImageN)
	}
	if value < 0 || value > int64(dto.MaxImageN) || (!allowZero && value == 0) {
		return 0, false, fmt.Errorf("%s must be an integer between 1 and %d", field, dto.MaxImageN)
	}
	if value == 0 {
		return 1, true, nil
	}
	return int(value), true, nil
}

// resolveOutboundImageCount inspects every vendor image quantity field in the
// outbound JSON body (n, parameters.n, batch_size, input.num_outputs,
// parameters.sampleCount / sample_count), rejecting out-of-range or negative
// values and returning the largest explicit count so neither pass-through nor
// parameter overrides can bypass image pre-consume billing.
func resolveOutboundImageCount(jsonData []byte, fallback int) (int, error) {
	var outbound struct {
		N          json.RawMessage `json:"n"`
		BatchSize  json.RawMessage `json:"batch_size"`
		Parameters json.RawMessage `json:"parameters"`
		Input      json.RawMessage `json:"input"`
	}
	if err := common.Unmarshal(jsonData, &outbound); err != nil {
		return 0, fmt.Errorf("invalid image billing parameters: %w", err)
	}

	resolved := 0
	found := false
	record := func(field string, raw json.RawMessage, allowZero bool) error {
		count, present, err := parseOutboundImageCountField(field, raw, allowZero)
		if err != nil {
			return err
		}
		if present {
			if !found || count > resolved {
				resolved = count
			}
			found = true
		}
		return nil
	}

	if err := record("n", outbound.N, true); err != nil {
		return 0, err
	}
	if err := record("batch_size", outbound.BatchSize, false); err != nil {
		return 0, err
	}

	if paramsRaw := bytes.TrimSpace(outbound.Parameters); len(paramsRaw) > 0 && !bytes.Equal(paramsRaw, []byte("null")) {
		var params struct {
			N                json.RawMessage `json:"n"`
			SampleCount      json.RawMessage `json:"sampleCount"`
			SampleCountSnake json.RawMessage `json:"sample_count"`
		}
		if err := common.Unmarshal(paramsRaw, &params); err != nil {
			return 0, fmt.Errorf("invalid image billing parameters: %w", err)
		}
		if err := record("parameters.n", params.N, false); err != nil {
			return 0, err
		}
		if err := record("parameters.sampleCount", params.SampleCount, false); err != nil {
			return 0, err
		}
		if err := record("parameters.sample_count", params.SampleCountSnake, false); err != nil {
			return 0, err
		}
	}

	if inputRaw := bytes.TrimSpace(outbound.Input); len(inputRaw) > 0 && inputRaw[0] == '{' {
		var input struct {
			NumOutputs json.RawMessage `json:"num_outputs"`
		}
		if err := common.Unmarshal(inputRaw, &input); err != nil {
			return 0, fmt.Errorf("invalid image billing parameters: %w", err)
		}
		if err := record("input.num_outputs", input.NumOutputs, false); err != nil {
			return 0, err
		}
	}

	if !found {
		if fallback < 1 || fallback > dto.MaxImageN {
			return 0, fmt.Errorf("n must be an integer between 1 and %d", dto.MaxImageN)
		}
		return fallback, nil
	}
	return resolved, nil
}

func resolveMultipartImageCount(formData url.Values, fallback int) (int, error) {
	resolved := fallback
	for key, values := range formData {
		if len(values) == 0 {
			continue
		}
		rawVal := strings.TrimSpace(values[0])
		if rawVal == "" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "batch_size", "num_outputs", "samplecount", "sample_count":
			parsed, err := strconv.Atoi(rawVal)
			if err != nil || parsed < 1 || parsed > dto.MaxImageN {
				return 0, fmt.Errorf("%s must be an integer between 1 and %d", key, dto.MaxImageN)
			}
			if parsed > resolved {
				resolved = parsed
			}
		case "parameters":
			var rawParams any
			if err := common.Unmarshal([]byte(rawVal), &rawParams); err != nil {
				return 0, fmt.Errorf("invalid image billing parameters: %w", err)
			}
			wrapped, err := common.Marshal(map[string]any{"parameters": rawParams})
			if err != nil {
				return 0, fmt.Errorf("invalid image billing parameters: %w", err)
			}
			count, err := resolveOutboundImageCount(wrapped, resolved)
			if err != nil {
				return 0, err
			}
			if count > resolved {
				resolved = count
			}
		case "input":
			if len(rawVal) > 0 && rawVal[0] == '{' {
				var rawInput any
				if err := common.Unmarshal([]byte(rawVal), &rawInput); err != nil {
					return 0, fmt.Errorf("invalid image billing parameters: %w", err)
				}
				wrapped, err := common.Marshal(map[string]any{"input": rawInput})
				if err != nil {
					return 0, fmt.Errorf("invalid image billing parameters: %w", err)
				}
				count, err := resolveOutboundImageCount(wrapped, resolved)
				if err != nil {
					return 0, err
				}
				if count > resolved {
					resolved = count
				}
			}
		}
	}
	return resolved, nil
}
