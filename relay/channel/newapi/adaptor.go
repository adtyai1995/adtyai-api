package newapi

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/claude"
	"github.com/QuantumNous/new-api/relay/channel/gemini"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
)

type Adaptor struct {
	openaiAdaptor openai.Adaptor
	claudeAdaptor claude.Adaptor
	geminiAdaptor gemini.Adaptor
}

func (a *Adaptor) Init(info *relaycommon.RelayInfo) {
	a.openaiAdaptor.Init(info)
	a.claudeAdaptor.Init(info)
	a.geminiAdaptor.Init(info)
}

func (a *Adaptor) GetRequestURL(info *relaycommon.RelayInfo) (string, error) {
	if info.RelayMode == relayconstant.RelayModeAlphaSearch {
		return relaycommon.GetFullRequestURL(info.ChannelBaseUrl, "/v1/alpha/search", info.ChannelType), nil
	}
	requestPath := info.RequestURLPath
	if info.RelayMode == relayconstant.RelayModeRealtime && info.IsModelMapped && info.UpstreamModelName != "" {
		if parsed, err := url.Parse(requestPath); err == nil {
			q := parsed.Query()
			q.Set("model", info.UpstreamModelName)
			parsed.RawQuery = q.Encode()
			requestPath = parsed.String()
		}
	} else if info.RelayFormat == types.RelayFormatGemini && info.UpstreamModelName != "" {
		rewritten, err := rewriteGeminiModelInPath(requestPath, info.UpstreamModelName)
		if err != nil {
			return "", err
		}
		requestPath = rewritten
	}
	return relaycommon.GetFullRequestURL(info.ChannelBaseUrl, requestPath, info.ChannelType), nil
}

func rewriteGeminiModelInPath(rawPath, upstreamModel string) (string, error) {
	if err := relaycommon.ValidateURLPathModelSegment(upstreamModel); err != nil {
		return "", err
	}
	pathPart, queryPart, hasQuery := strings.Cut(rawPath, "?")
	idx := strings.Index(pathPart, "/models/")
	if idx < 0 {
		if strings.HasPrefix(pathPart, "/v1/engines/") && strings.HasSuffix(pathPart, "/embeddings") {
			rewritten := "/v1/engines/" + url.PathEscape(upstreamModel) + "/embeddings"
			if hasQuery {
				return rewritten + "?" + queryPart, nil
			}
			return rewritten, nil
		}
		return "", errors.New("invalid gemini request path")
	}
	rest := pathPart[idx+len("/models/"):]
	if rest == "" || strings.Contains(rest, "..") || strings.ContainsAny(rest, "/\\?#&%") {
		return "", errors.New("invalid gemini request path")
	}
	colon := strings.LastIndexByte(rest, ':')
	if colon <= 0 || colon+1 >= len(rest) {
		return "", errors.New("invalid gemini request path")
	}
	action := rest[colon+1:]
	if !relaycommon.IsAllowedGeminiRelayAction(action) {
		return "", fmt.Errorf("unsupported gemini action: %s", action)
	}
	rewritten := pathPart[:idx+len("/models/")] + url.PathEscape(upstreamModel) + ":" + action
	if hasQuery {
		return rewritten + "?" + queryPart, nil
	}
	return rewritten, nil
}

func (a *Adaptor) SetupRequestHeader(c *gin.Context, req *http.Header, info *relaycommon.RelayInfo) error {
	channel.SetupApiRequestHeader(info, c, req)
	req.Set("Authorization", "Bearer "+info.ApiKey)

	switch info.RelayFormat {
	case types.RelayFormatClaude:
		req.Set("x-api-key", info.ApiKey)
		if req.Get("anthropic-version") == "" {
			anthropicVersion := c.Request.Header.Get("anthropic-version")
			if anthropicVersion == "" {
				anthropicVersion = "2023-06-01"
			}
			req.Set("anthropic-version", anthropicVersion)
		}
		claude.CommonClaudeHeadersOperation(c, req, info)
	case types.RelayFormatGemini:
		req.Set("x-goog-api-key", info.ApiKey)
	}
	return nil
}

func (a *Adaptor) ConvertOpenAIRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeneralOpenAIRequest) (any, error) {
	if request == nil {
		return nil, errors.New("request is nil")
	}
	return request, nil
}

func (a *Adaptor) ConvertOpenAIResponsesRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.OpenAIResponsesRequest) (any, error) {
	return request, nil
}

func (a *Adaptor) ConvertEmbeddingRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.EmbeddingRequest) (any, error) {
	return request, nil
}

func (a *Adaptor) ConvertClaudeRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.ClaudeRequest) (any, error) {
	if request == nil {
		return nil, errors.New("request is nil")
	}
	return a.claudeAdaptor.ConvertClaudeRequest(c, info, request)
}

func (a *Adaptor) ConvertGeminiRequest(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeminiChatRequest) (any, error) {
	if request == nil {
		return nil, errors.New("request is nil")
	}
	return a.geminiAdaptor.ConvertGeminiRequest(c, info, request)
}

func (a *Adaptor) ConvertImageRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.ImageRequest) (any, error) {
	return a.openaiAdaptor.ConvertImageRequest(c, info, request)
}

func (a *Adaptor) ConvertRerankRequest(c *gin.Context, relayMode int, request dto.RerankRequest) (any, error) {
	return nil, types.NewErrorWithStatusCode(errors.New("endpoint not supported"), types.ErrorCodeChannelEndpointUnsupported, http.StatusNotImplemented)
}

func (a *Adaptor) ConvertAudioRequest(c *gin.Context, info *relaycommon.RelayInfo, request dto.AudioRequest) (io.Reader, error) {
	return nil, errors.New("endpoint not supported")
}

func (a *Adaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (any, error) {
	if info != nil && info.RelayMode == relayconstant.RelayModeRealtime {
		return channel.DoWssRequest(a, c, info, requestBody)
	}
	if _, ok := requestBody.(channel.ContentTypeBody); ok ||
		(info != nil && info.RelayMode == relayconstant.RelayModeImagesEdits &&
			(c == nil || c.Request == nil || !strings.Contains(strings.ToLower(c.Request.Header.Get("Content-Type")), "application/json"))) {
		return channel.DoFormRequest(a, c, info, requestBody)
	}
	return channel.DoApiRequest(a, c, info, requestBody)
}

func (a *Adaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (usage any, err *types.NewAPIError) {
	switch info.RelayFormat {
	case types.RelayFormatClaude:
		return a.claudeAdaptor.DoResponse(c, resp, info)
	case types.RelayFormatGemini:
		return a.geminiAdaptor.DoResponse(c, resp, info)
	default:
		return a.openaiAdaptor.DoResponse(c, resp, info)
	}
}

func (a *Adaptor) GetModelList() []string {
	return ModelList
}

func (a *Adaptor) GetChannelName() string {
	return ChannelName
}
