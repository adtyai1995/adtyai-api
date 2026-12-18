package relay

import (
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	appdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

var alphaSearchAllowedChannels = []int{
	constant.ChannelTypeSub2API,
	constant.ChannelTypeNewAPI,
	constant.ChannelTypeCodex,
	constant.ChannelTypeAdvancedCustom,
}

func AlphaSearchHelper(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	request, ok := info.Request.(*appdto.AlphaSearchRequest)
	if !ok {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("invalid request type, expected *appdto.AlphaSearchRequest, got %T", info.Request),
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}

	_, apiErr := relayRawToolRequest(
		c,
		info,
		request,
		request.RawBody,
		alphaSearchAllowedChannels,
		"channel does not support /v1/alpha/search",
		true,
	)
	if apiErr != nil {
		return apiErr
	}

	// Upstream alpha search returns no usage; bill one web_search_preview call.
	info.SetBillableToolCount(dto.BuildInToolWebSearchPreview, 1)

	if err := service.PostTextConsumeQuota(c, info, &dto.Usage{}, nil); err != nil {
		return types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
	}
	return nil
}

// relayRawToolRequest forwards a raw JSON tool endpoint (/v1/alpha/search,
// DeepSeek Search/Fetch) after validating the channel whitelist, rewriting any
// mapped model name, applying ParamOverride, and copying the upstream response.
func relayRawToolRequest(
	c *gin.Context,
	info *relaycommon.RelayInfo,
	request dto.Request,
	rawBody []byte,
	allowedChannels []int,
	unsupportedMsg string,
	copyContentType bool,
) ([]byte, *types.NewAPIError) {
	info.InitChannelMeta(c)

	if !slices.Contains(allowedChannels, info.ChannelType) {
		// Allow retry onto another channel that supports this endpoint without
		// disabling or cooling down this healthy channel.
		return nil, types.NewErrorWithStatusCode(
			errors.New(unsupportedMsg),
			types.ErrorCodeChannelEndpointUnsupported,
			http.StatusNotImplemented,
		)
	}

	if err := helper.ModelMappedHelper(c, info, request); err != nil {
		return nil, types.NewError(err, types.ErrorCodeChannelModelMappedError, types.ErrOptionWithSkipRetry())
	}

	jsonData, err := buildAlphaSearchRequestBody(rawBody, info.OriginModelName, info.UpstreamModelName)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}

	if len(info.ParamOverride) > 0 {
		jsonData, err = relaycommon.ApplyParamOverrideWithRelayInfo(jsonData, info)
		if err != nil {
			return nil, newAPIErrorFromParamOverride(err)
		}
	}

	logger.LogDebug(c, "requestBody: %s", jsonData)
	body, closer, err := relaycommon.NewOutboundJSONBody(jsonData)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	defer closer.Close()

	adaptor := GetAdaptor(info.ApiType)
	if adaptor == nil {
		return nil, types.NewError(fmt.Errorf("invalid api type: %d", info.ApiType), types.ErrorCodeInvalidApiType, types.ErrOptionWithSkipRetry())
	}
	adaptor.Init(info)

	resp, err := adaptor.DoRequest(c, info, body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
	}

	statusCodeMappingStr := c.GetString("status_code_mapping")
	httpResp, ok := resp.(*http.Response)
	if !ok || httpResp == nil {
		return nil, types.NewOpenAIError(errors.New("invalid http response"), types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
	}
	defer httpResp.Body.Close()

	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		apiErr := service.RelayErrorHandler(c.Request.Context(), httpResp, false)
		service.ResetStatusCode(apiErr, statusCodeMappingStr)
		return nil, apiErr
	}

	responseBody, apiErr := helper.ReadResponseBody(c, httpResp, types.ErrorCodeReadResponseBodyFailed)
	if apiErr != nil {
		return nil, apiErr
	}
	if copyContentType {
		if contentType := httpResp.Header.Get("Content-Type"); contentType != "" {
			c.Writer.Header().Set("Content-Type", contentType)
		}
	}
	service.IOCopyBytesGracefully(c, httpResp, responseBody)
	info.MarkTrafficResponse()
	return responseBody, nil
}

// buildAlphaSearchRequestBody returns RawBody unchanged unless the model was
// mapped, in which case only the "model" field is rewritten so unknown fields
// are preserved.
func buildAlphaSearchRequestBody(rawBody []byte, originModel, upstreamModel string) ([]byte, error) {
	if len(rawBody) == 0 {
		return nil, errors.New("empty alpha search request body")
	}
	if upstreamModel == "" || upstreamModel == originModel {
		return rawBody, nil
	}
	var body map[string]any
	if err := common.Unmarshal(rawBody, &body); err != nil {
		return nil, err
	}
	if body == nil {
		return nil, errors.New("request body must be a JSON object")
	}
	body["model"] = upstreamModel
	return common.Marshal(body)
}
