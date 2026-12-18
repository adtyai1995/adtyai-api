package vertex

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	appdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/claude"
	"github.com/QuantumNous/new-api/relay/channel/gemini"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"

	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
)

const (
	RequestModeClaude     = 1
	RequestModeGemini     = 2
	RequestModeOpenSource = 3
)

var claudeModelMap = map[string]string{
	"claude-3-sonnet-20240229":   "claude-3-sonnet@20240229",
	"claude-3-opus-20240229":     "claude-3-opus@20240229",
	"claude-3-haiku-20240307":    "claude-3-haiku@20240307",
	"claude-3-5-sonnet-20240620": "claude-3-5-sonnet@20240620",
	"claude-3-5-sonnet-20241022": "claude-3-5-sonnet-v2@20241022",
	"claude-3-7-sonnet-20250219": "claude-3-7-sonnet@20250219",
	"claude-sonnet-4-20250514":   "claude-sonnet-4@20250514",
	"claude-opus-4-20250514":     "claude-opus-4@20250514",
	"claude-opus-4-1-20250805":   "claude-opus-4-1@20250805",
	"claude-sonnet-4-5-20250929": "claude-sonnet-4-5@20250929",
	"claude-haiku-4-5-20251001":  "claude-haiku-4-5@20251001",
	"claude-opus-4-5-20251101":   "claude-opus-4-5@20251101",
	"claude-opus-4-6":            "claude-opus-4-6",
	"claude-opus-4-7":            "claude-opus-4-7",
	"claude-opus-4-8":            "claude-opus-4-8",
}

const anthropicVersion = "vertex-2023-10-16"

type Adaptor struct {
	RequestMode        int
	AccountCredentials Credentials
}

func isUnsupportedGeminiNativeEmbedding(c *gin.Context, info *relaycommon.RelayInfo) bool {
	if info != nil {
		if info.RelayFormat == types.RelayFormatGemini && info.RelayMode == constant.RelayModeEmbeddings {
			return true
		}
		if info.IsGeminiBatchEmbedding || helper.IsGeminiEmbeddingPath(info.RequestURLPath) {
			return true
		}
	}
	if c != nil && c.Request != nil && helper.IsGeminiEmbeddingPath(c.Request.URL.Path) {
		return true
	}
	return false
}

func unsupportedVertexGeminiNativeEmbeddingError() error {
	return types.NewErrorWithStatusCode(
		errors.New("Vertex AI channels do not support Gemini native embedding endpoints (:embedContent / :batchEmbedContents); use /v1/embeddings instead"),
		types.ErrorCodeInvalidRequest,
		http.StatusBadRequest,
		types.ErrOptionWithSkipRetry(),
	)
}

func (a *Adaptor) ConvertGeminiRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeminiChatRequest) (any, error) {
	if isUnsupportedGeminiNativeEmbedding(c, info) {
		return nil, unsupportedVertexGeminiNativeEmbeddingError()
	}
	// Vertex AI's generateContent schema does not expose the Gemini API's
	// function-call identity fields. Strip both sides at this provider boundary.
	if model_setting.GetGeminiSettings().RemoveFunctionResponseIdEnabled {
		removeFunctionCallIDs(request)
	}
	geminiAdaptor := gemini.Adaptor{}
	return geminiAdaptor.ConvertGeminiRequest(c, info, request)
}

func removeFunctionCallIDs(request *dto.GeminiChatRequest) {
	if request == nil {
		return
	}

	if len(request.Contents) > 0 {
		for i := range request.Contents {
			if len(request.Contents[i].Parts) == 0 {
				continue
			}
			for j := range request.Contents[i].Parts {
				part := &request.Contents[i].Parts[j]
				if part.FunctionCall != nil {
					part.FunctionCall.ID = ""
				}
				if part.FunctionResponse != nil && len(part.FunctionResponse.ID) > 0 {
					part.FunctionResponse.ID = nil
				}
			}
		}
	}

	if len(request.Requests) > 0 {
		for i := range request.Requests {
			removeFunctionCallIDs(&request.Requests[i])
		}
	}
}

func isVertexEmbeddingModel(modelName string) bool {
	return strings.HasPrefix(modelName, "text-embedding") ||
		strings.HasPrefix(modelName, "embedding") ||
		strings.HasPrefix(modelName, "gemini-embedding") ||
		strings.HasPrefix(modelName, "multimodalembedding")
}

func (a *Adaptor) ConvertClaudeRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.ClaudeRequest) (any, error) {
	if a.RequestMode == RequestModeGemini {
		geminiAdaptor := gemini.Adaptor{}
		converted, err := geminiAdaptor.ConvertClaudeRequest(c, info, request)
		if err != nil {
			return nil, err
		}
		if geminiReq, ok := converted.(*dto.GeminiChatRequest); ok && model_setting.GetGeminiSettings().RemoveFunctionResponseIdEnabled {
			removeFunctionCallIDs(geminiReq)
		}
		c.Set("request_model", info.UpstreamModelName)
		return converted, nil
	}
	if a.RequestMode == RequestModeOpenSource {
		result, err := service.ConvertRequest(c, info, types.RelayFormatOpenAI, request)
		if err != nil {
			return nil, err
		}
		c.Set("request_model", info.UpstreamModelName)
		return result.Value, nil
	}
	claudeAdaptor := claude.Adaptor{}
	if _, err := claudeAdaptor.ConvertClaudeRequest(c, info, request); err != nil {
		return nil, err
	}
	if v, ok := claudeModelMap[info.UpstreamModelName]; ok {
		c.Set("request_model", v)
	} else {
		c.Set("request_model", request.Model)
	}
	vertexClaudeReq := copyRequest(request, anthropicVersion)
	return vertexClaudeReq, nil
}

func (a *Adaptor) ConvertAudioRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.AudioRequest) (io.Reader, error) {
	//TODO implement me
	return nil, errors.New("not implemented")
}

func (a *Adaptor) ConvertImageRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.ImageRequest) (any, error) {
	geminiAdaptor := gemini.Adaptor{}
	return geminiAdaptor.ConvertImageRequest(c, info, request)
}

// OutboundImageCount reads the image count of the Imagen body
// ConvertImageRequest builds (or a pass-through / param-overridden Imagen body).
func (a *Adaptor) OutboundImageCount(body []byte) (*uint, error) {
	geminiAdaptor := gemini.Adaptor{}
	return geminiAdaptor.OutboundImageCount(body)
}

func (a *Adaptor) Init(info *relaycommon.RelayInfo) {
	if strings.HasPrefix(info.UpstreamModelName, "claude") {
		a.RequestMode = RequestModeClaude
	} else if strings.Contains(info.UpstreamModelName, "llama") ||
		// open source models
		strings.Contains(info.UpstreamModelName, "-maas") {
		a.RequestMode = RequestModeOpenSource
	} else {
		a.RequestMode = RequestModeGemini
	}
}

func (a *Adaptor) getRequestUrl(info *relaycommon.RelayInfo, modelName, suffix string) (string, error) {
	region := GetModelRegion(info.ApiVersion, info.OriginModelName)
	googleAPIVersion := DefaultAPIVersion
	if info.ChannelOtherSettings.VertexAPIVersion != "" {
		googleAPIVersion = info.ChannelOtherSettings.VertexAPIVersion
	}
	if a.RequestMode == RequestModeGemini || a.RequestMode == RequestModeClaude {
		if err := relaycommon.ValidateURLPathModelSegment(modelName); err != nil {
			return "", err
		}
	}
	if info.ChannelOtherSettings.VertexKeyType != appdto.VertexKeyTypeAPIKey {
		adc := &Credentials{}
		if err := common.Unmarshal([]byte(info.ApiKey), adc); err != nil {
			return "", fmt.Errorf("failed to decode credentials file: %w", err)
		}
		a.AccountCredentials = *adc

		if a.RequestMode == RequestModeGemini {
			return BuildGoogleModelURL(info.ChannelBaseUrl, googleAPIVersion, adc.ProjectID, region, modelName, suffix), nil
		} else if a.RequestMode == RequestModeClaude {
			return BuildAnthropicModelURL(info.ChannelBaseUrl, DefaultAPIVersion, adc.ProjectID, region, modelName, suffix), nil
		} else if a.RequestMode == RequestModeOpenSource {
			return BuildOpenSourceChatCompletionsURL(info.ChannelBaseUrl, adc.ProjectID, region), nil
		}
	} else {
		// An API key carries no project. Without a configured project ID the URL
		// keeps the express-mode form, which has no region in its path.
		// Pass the API key via x-goog-api-key header in SetupRequestHeader instead
		// of embedding credentials into URL query strings.
		projectID := strings.TrimSpace(info.ChannelOtherSettings.VertexProjectID)
		if a.RequestMode == RequestModeGemini {
			return BuildGoogleModelURL(info.ChannelBaseUrl, googleAPIVersion, projectID, region, modelName, suffix), nil
		} else if a.RequestMode == RequestModeClaude {
			return BuildAnthropicModelURL(info.ChannelBaseUrl, DefaultAPIVersion, projectID, region, modelName, suffix), nil
		}
	}
	return "", errors.New("unsupported request mode")
}

func (a *Adaptor) GetRequestURL(info *relaycommon.RelayInfo) (string, error) {
	if isUnsupportedGeminiNativeEmbedding(nil, info) {
		return "", unsupportedVertexGeminiNativeEmbeddingError()
	}
	suffix := ""
	if a.RequestMode == RequestModeGemini {
		if info.IsStream {
			suffix = "streamGenerateContent?alt=sse"
		} else {
			suffix = "generateContent"
		}

		if strings.HasPrefix(info.UpstreamModelName, "imagen") || info.RelayMode == constant.RelayModeEmbeddings || isVertexEmbeddingModel(info.UpstreamModelName) {
			suffix = "predict"
		}
		return a.getRequestUrl(info, info.UpstreamModelName, suffix)
	} else if a.RequestMode == RequestModeClaude {
		if info.IsStream {
			suffix = "streamRawPredict?alt=sse"
		} else {
			suffix = "rawPredict"
		}
		model := info.UpstreamModelName
		if v, ok := claudeModelMap[info.UpstreamModelName]; ok {
			model = v
		}
		return a.getRequestUrl(info, model, suffix)
	} else if a.RequestMode == RequestModeOpenSource {
		return a.getRequestUrl(info, "", "")
	}
	return "", errors.New("unsupported request mode")
}

func (a *Adaptor) SetupRequestHeader(c *gin.Context, req *http.Header, info *relaycommon.RelayInfo) error {
	channel.SetupApiRequestHeader(info, c, req)
	if info.ChannelOtherSettings.VertexKeyType != appdto.VertexKeyTypeAPIKey {
		accessToken, err := getAccessToken(a, info)
		if err != nil {
			return err
		}
		req.Set("Authorization", "Bearer "+accessToken)
	} else if strings.TrimSpace(info.ApiKey) != "" {
		req.Set("x-goog-api-key", info.ApiKey)
	}
	if a.AccountCredentials.ProjectID != "" {
		req.Set("x-goog-user-project", a.AccountCredentials.ProjectID)
	}
	if strings.Contains(info.UpstreamModelName, "claude") {
		claude.CommonClaudeHeadersOperation(c, req, info)
	}
	if info != nil && info.RelayMode == constant.RelayModeImagesEdits &&
		!info.ChannelSetting.PassThroughBodyEnabled &&
		!model_setting.GetGlobalSettings().PassThroughRequestEnabled {
		req.Set("Content-Type", gin.MIMEJSON)
	}
	return nil
}

func (a *Adaptor) ConvertOpenAIRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeneralOpenAIRequest) (any, error) {
	if request == nil {
		return nil, errors.New("request is nil")
	}
	if a.RequestMode == RequestModeGemini && strings.HasPrefix(info.UpstreamModelName, "imagen") {
		if info.IsStream {
			helper.StopStreamKeepAlive(c)
			info.DisablePing = true
		}
		prompt := ""
		for _, m := range request.Messages {
			if m.Role == "user" {
				prompt = m.StringContent()
				if prompt != "" {
					break
				}
			}
		}
		if prompt == "" {
			if p, ok := request.Prompt.(string); ok {
				prompt = p
			}
		}
		if prompt == "" {
			return nil, errors.New("prompt is required for image generation")
		}

		imgReq := dto.ImageRequest{
			Model:  request.Model,
			Prompt: prompt,
			N:      lo.ToPtr(uint(1)),
			Size:   "1024x1024",
		}
		if request.N != nil && *request.N != 1 {
			return nil, fmt.Errorf("imagen via chat completions supports n=1; use /v1/images/generations for multiple images")
		}
		if request.Size != "" {
			imgReq.Size = request.Size
		}
		if len(request.ExtraBody) > 0 {
			var extra map[string]any
			if err := common.Unmarshal(request.ExtraBody, &extra); err == nil {
				if nVal, exists := extra["n"]; exists {
					n, ok := nVal.(float64)
					if !ok || n != 1 {
						return nil, fmt.Errorf("imagen via chat completions supports n=1; use /v1/images/generations for multiple images")
					}
				}
				if size, ok := extra["size"].(string); ok {
					imgReq.Size = size
				}
				// accept aspectRatio in extra body (top-level or under parameters)
				if ar, ok := extra["aspectRatio"].(string); ok && ar != "" {
					imgReq.Size = ar
				}
				if params, ok := extra["parameters"].(map[string]any); ok {
					if ar, ok := params["aspectRatio"].(string); ok && ar != "" {
						imgReq.Size = ar
					}
				}
			}
		}
		c.Set("request_model", request.Model)
		return a.ConvertImageRequest(c, info, imgReq)
	}
	if a.RequestMode == RequestModeClaude {
		result, err := service.ConvertRequest(c, info, types.RelayFormatClaude, request)
		if err != nil {
			return nil, err
		}
		claudeReq, ok := result.Value.(*dto.ClaudeRequest)
		if !ok {
			return nil, fmt.Errorf("expected Anthropic Messages request, got %T", result.Value)
		}
		vertexClaudeReq := copyRequest(claudeReq, anthropicVersion)
		c.Set("request_model", claudeReq.Model)
		info.UpstreamModelName = claudeReq.Model
		return vertexClaudeReq, nil
	} else if a.RequestMode == RequestModeGemini {
		result, err := service.ConvertRequest(c, info, types.RelayFormatGemini, request)
		if err != nil {
			return nil, err
		}
		geminiRequest, ok := result.Value.(*dto.GeminiChatRequest)
		if !ok {
			return nil, fmt.Errorf("expected Gemini generateContent request, got %T", result.Value)
		}
		if model_setting.GetGeminiSettings().RemoveFunctionResponseIdEnabled {
			removeFunctionCallIDs(geminiRequest)
		}
		c.Set("request_model", request.Model)
		return geminiRequest, nil
	} else if a.RequestMode == RequestModeOpenSource {
		return request, nil
	}
	return nil, errors.New("unsupported request mode")
}

func (a *Adaptor) ConvertRerankRequest(c *gin.Context, relayMode int, request dto.RerankRequest) (any, error) {
	return nil, nil
}

func (a *Adaptor) ConvertEmbeddingRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.EmbeddingRequest) (any, error) {
	if a.RequestMode != RequestModeGemini {
		return nil, errors.New("embedding is only supported for Vertex Google/Gemini embedding models")
	}
	if request.Input == nil {
		return nil, errors.New("input is required")
	}
	if items, ok := request.Input.([]any); ok && slices.ContainsFunc(items, func(item any) bool {
		_, isPart := item.(map[string]any)
		return isPart
	}) {
		return nil, types.NewErrorWithStatusCode(
			errors.New("vertex embedding models accept only plain text input; images, videos and other content parts are not supported"),
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}
	inputs := request.ParseInput()
	if len(inputs) == 0 {
		return nil, errors.New("input is empty")
	}
	instances := make([]map[string]any, 0, len(inputs))
	for _, input := range inputs {
		instances = append(instances, map[string]any{"content": input})
	}
	payload := map[string]any{
		"instances": instances,
	}
	if dimensions := lo.FromPtrOr(request.Dimensions, 0); dimensions > 0 {
		payload["parameters"] = map[string]any{
			"outputDimensionality": dimensions,
		}
	}
	return payload, nil
}

func (a *Adaptor) ConvertOpenAIResponsesRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.OpenAIResponsesRequest) (any, error) {
	switch a.RequestMode {
	case RequestModeGemini:
		geminiAdaptor := gemini.Adaptor{}
		converted, err := geminiAdaptor.ConvertOpenAIResponsesRequest(c, info, request)
		if err != nil {
			return nil, err
		}
		if geminiReq, ok := converted.(*dto.GeminiChatRequest); ok && model_setting.GetGeminiSettings().RemoveFunctionResponseIdEnabled {
			removeFunctionCallIDs(geminiReq)
		}
		c.Set("request_model", info.UpstreamModelName)
		return converted, nil
	case RequestModeClaude:
		claudeAdaptor := claude.Adaptor{}
		converted, err := claudeAdaptor.ConvertOpenAIResponsesRequest(c, info, request)
		if err != nil {
			return nil, err
		}
		claudeReq, ok := converted.(*dto.ClaudeRequest)
		if !ok {
			return nil, fmt.Errorf("expected Anthropic Messages request, got %T", converted)
		}
		if v, exists := claudeModelMap[info.UpstreamModelName]; exists {
			c.Set("request_model", v)
		} else {
			c.Set("request_model", claudeReq.Model)
		}
		return copyRequest(claudeReq, anthropicVersion), nil
	case RequestModeOpenSource:
		result, err := service.ConvertRequest(c, info, types.RelayFormatOpenAI, &request)
		if err != nil {
			return nil, err
		}
		c.Set("request_model", info.UpstreamModelName)
		return result.Value, nil
	default:
		return nil, errors.New("unsupported request mode")
	}
}

func (a *Adaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (any, error) {
	if isUnsupportedGeminiNativeEmbedding(c, info) {
		return nil, unsupportedVertexGeminiNativeEmbeddingError()
	}
	if info != nil && (info.RelayMode == constant.RelayModeImagesGenerations || info.RelayMode == constant.RelayModeImagesEdits) && info.IsStream {
		return nil, types.NewErrorWithStatusCode(errors.New("streaming image generation is not supported for this channel"), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	if info != nil && strings.HasPrefix(info.UpstreamModelName, "imagen") && info.IsStream && !info.IsChannelTest {
		nonStreamInfo := *info
		nonStreamInfo.IsStream = false
		return channel.DoApiRequest(a, c, &nonStreamInfo, requestBody)
	}
	return channel.DoApiRequest(a, c, info, requestBody)
}

func (a *Adaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (usage any, err *types.NewAPIError) {
	if strings.HasPrefix(info.UpstreamModelName, "imagen") {
		return gemini.GeminiImageHandler(c, info, resp)
	}
	if a.RequestMode == RequestModeGemini && (info.RelayMode == constant.RelayModeEmbeddings || isVertexEmbeddingModel(info.UpstreamModelName)) {
		return VertexEmbeddingHandler(c, info, resp)
	}
	claudeAdaptor := claude.Adaptor{}
	if info.IsStream {
		switch a.RequestMode {
		case RequestModeClaude:
			return claudeAdaptor.DoResponse(c, resp, info)
		case RequestModeGemini:
			if info.RelayMode == constant.RelayModeResponses {
				return gemini.GeminiResponsesStreamHandler(c, info, resp)
			}
			if info.RelayMode == constant.RelayModeGemini {
				return gemini.GeminiTextGenerationStreamHandler(c, info, resp)
			}
			return gemini.GeminiChatStreamHandler(c, info, resp)
		case RequestModeOpenSource:
			if info.RelayMode == constant.RelayModeResponses {
				return openai.OaiChatToResponsesStreamHandler(c, info, resp)
			}
			return openai.OaiStreamHandler(c, info, resp)
		}
	} else {
		switch a.RequestMode {
		case RequestModeClaude:
			return claudeAdaptor.DoResponse(c, resp, info)
		case RequestModeGemini:
			if info.RelayMode == constant.RelayModeResponses {
				return gemini.GeminiResponsesHandler(c, info, resp)
			}
			if info.RelayMode == constant.RelayModeGemini {
				return gemini.GeminiTextGenerationHandler(c, info, resp)
			}
			return gemini.GeminiChatHandler(c, info, resp)
		case RequestModeOpenSource:
			if info.RelayMode == constant.RelayModeResponses {
				return openai.OaiChatToResponsesHandler(c, info, resp)
			}
			return openai.OpenaiHandler(c, info, resp)
		}
	}
	return
}

func (a *Adaptor) GetModelList() []string {
	// Vertex and the direct vendor APIs have independent model lifecycles.
	return append([]string(nil), ModelList...)
}

func (a *Adaptor) GetChannelName() string {
	return ChannelName
}
