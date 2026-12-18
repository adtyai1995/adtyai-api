package aws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	appdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/claude"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"

	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	bedrockruntimeTypes "github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
	"github.com/aws/smithy-go/auth/bearer"
)

// getAwsErrorStatusCode extracts HTTP status code from AWS SDK error
func getAwsErrorStatusCode(err error) int {
	// Check for HTTP response error which contains status code
	var httpErr interface{ HTTPStatusCode() int }
	if errors.As(err, &httpErr) {
		return httpErr.HTTPStatusCode()
	}
	// Default to 500 if we can't determine the status code
	return http.StatusInternalServerError
}

func newAwsInvokeContext(parent context.Context) (context.Context, context.CancelFunc) {
	if common.RelayTimeout <= 0 {
		return context.WithCancel(parent)
	}
	return context.WithTimeout(parent, time.Duration(common.RelayTimeout)*time.Second)
}

func newAwsInvokeError(requestContext context.Context, err error, operation string) *types.NewAPIError {
	if requestContext != nil && errors.Is(requestContext.Err(), context.Canceled) {
		return types.NewError(
			fmt.Errorf("%s: %w", operation, err),
			types.ErrorCodeRequestCancelled,
			types.ErrOptionWithStatusCode(499),
			types.ErrOptionWithSkipRetry(),
		)
	}
	options := make([]types.NewAPIErrorOptions, 0, 1)
	if requestContext != nil && requestContext.Err() != nil {
		options = append(options, types.ErrOptionWithSkipRetry())
	}
	return types.NewOpenAIError(
		fmt.Errorf("%s: %w", operation, err),
		types.ErrorCodeAwsInvokeError,
		getAwsErrorStatusCode(err),
		options...,
	)
}

func newAwsClient(c *gin.Context, info *relaycommon.RelayInfo) (*bedrockruntime.Client, error) {
	httpClient, err := service.GetHttpClientWithProxySettings(info.ChannelSetting.Proxy, info.ChannelSetting)
	if err != nil {
		return nil, fmt.Errorf("new proxy http client failed: %w", err)
	}

	awsSecret := strings.Split(info.ApiKey, "|")
	var client *bedrockruntime.Client
	switch len(awsSecret) {
	case 2:
		apiKey := strings.TrimSpace(awsSecret[0])
		region := strings.TrimSpace(awsSecret[1])
		if apiKey == "" || region == "" {
			return nil, errors.New("invalid aws api key, should be in format of <api-key>|<region>")
		}
		client = bedrockruntime.New(bedrockruntime.Options{
			Region:                  region,
			BearerAuthTokenProvider: bearer.StaticTokenProvider{Token: bearer.Token{Value: apiKey}},
			HTTPClient:              httpClient,
		})
	case 3:
		if info.ChannelOtherSettings.AwsKeyType == appdto.AwsKeyTypeApiKey {
			return nil, errors.New("invalid aws api key, should be in format of <api-key>|<region>")
		}
		ak := strings.TrimSpace(awsSecret[0])
		sk := strings.TrimSpace(awsSecret[1])
		region := strings.TrimSpace(awsSecret[2])
		if ak == "" || sk == "" || region == "" {
			return nil, errors.New("invalid aws secret key")
		}
		client = bedrockruntime.New(bedrockruntime.Options{
			Region:      region,
			Credentials: aws.NewCredentialsCache(credentials.NewStaticCredentialsProvider(ak, sk, "")),
			HTTPClient:  httpClient,
		})
	default:
		return nil, errors.New("invalid aws secret key")
	}

	return client, nil
}

func doAwsClientRequest(c *gin.Context, info *relaycommon.RelayInfo, a *Adaptor, requestBody io.Reader) (any, error) {
	awsCli, err := newAwsClient(c, info)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeChannelAwsClientError)
	}
	a.AwsClient = awsCli

	// 获取对应的AWS模型ID
	awsModelId := getAwsModelID(info.UpstreamModelName)

	awsRegionPrefix := getAwsRegionPrefix(awsCli.Options().Region)
	canCrossRegion := awsModelCanCrossRegion(awsModelId, awsRegionPrefix)
	if canCrossRegion {
		awsModelId = awsModelCrossRegion(awsModelId, awsRegionPrefix)
	}

	// init empty request.header
	requestHeader := http.Header{}
	a.SetupRequestHeader(c, &requestHeader, info)
	headerOverride, err := channel.ResolveHeaderOverride(info, c)
	if err != nil {
		return nil, err
	}
	for key, value := range headerOverride {
		if relaycommon.IsBlockedOverrideHeader(key) {
			continue
		}
		requestHeader.Set(key, value)
	}

	if isNovaModel(awsModelId) {
		a.IsNova = true
		var novaReq *NovaRequest
		err = common.DecodeJson(requestBody, &novaReq)
		if err != nil {
			return nil, types.NewError(fmt.Errorf("decode nova request fail: %w", err), types.ErrorCodeBadRequestBody)
		}

		// 使用InvokeModel API，但使用Nova格式的请求体
		awsReq := &bedrockruntime.InvokeModelInput{
			ModelId:     aws.String(awsModelId),
			Accept:      aws.String("application/json"),
			ContentType: aws.String("application/json"),
		}

		reqBody, err := common.Marshal(novaReq)
		if err != nil {
			return nil, types.NewError(fmt.Errorf("marshal nova request: %w", err), types.ErrorCodeBadResponseBody)
		}
		awsReq.Body = reqBody
		a.AwsReq = awsReq
		return nil, nil
	} else {
		awsClaudeReq, err := formatRequest(requestBody, requestHeader)
		if err != nil {
			return nil, types.NewError(fmt.Errorf("format aws request fail: %w", err), types.ErrorCodeBadRequestBody)
		}

		if info.IsStream {
			awsReq := &bedrockruntime.InvokeModelWithResponseStreamInput{
				ModelId:     aws.String(awsModelId),
				Accept:      aws.String("application/json"),
				ContentType: aws.String("application/json"),
			}
			awsReq.Body, err = buildAwsRequestBody(c, info, awsClaudeReq, requestHeader)
			if err != nil {
				return nil, types.NewError(fmt.Errorf("marshal aws request fail: %w", err), types.ErrorCodeBadRequestBody)
			}
			a.AwsReq = awsReq
			return nil, nil
		} else {
			awsReq := &bedrockruntime.InvokeModelInput{
				ModelId:     aws.String(awsModelId),
				Accept:      aws.String("application/json"),
				ContentType: aws.String("application/json"),
			}
			awsReq.Body, err = buildAwsRequestBody(c, info, awsClaudeReq, requestHeader)
			if err != nil {
				return nil, types.NewError(fmt.Errorf("marshal aws request fail: %w", err), types.ErrorCodeBadRequestBody)
			}
			a.AwsReq = awsReq
			return nil, nil
		}
	}
}

const awsBedrockAnthropicVersion = "bedrock-2023-05-31"

// buildAwsRequestBody prepares the payload for AWS requests, applying passthrough rules when enabled.
func buildAwsRequestBody(c *gin.Context, info *relaycommon.RelayInfo, awsClaudeReq any, requestHeader http.Header) ([]byte, error) {
	if info != nil && info.RelayFormat == types.RelayFormatClaude &&
		(model_setting.GetGlobalSettings().PassThroughRequestEnabled || info.ChannelSetting.PassThroughBodyEnabled) {
		storage, err := common.GetBodyStorage(c)
		if err != nil {
			return nil, fmt.Errorf("get request body for pass-through fail: %w", err)
		}
		body, err := storage.Bytes()
		if err != nil {
			return nil, fmt.Errorf("get request body bytes fail: %w", err)
		}
		// Nested values keep the client's bytes and key order.
		var data map[string]json.RawMessage
		if err := common.Unmarshal(body, &data); err != nil {
			return nil, fmt.Errorf("pass-through unmarshal request body fail: %w", err)
		}
		if data == nil {
			return nil, errors.New("pass-through request body must be a JSON object")
		}
		delete(data, "model")
		delete(data, "stream")

		var existingVersion string
		if rawVersion, ok := data["anthropic_version"]; ok && len(rawVersion) > 0 {
			_ = common.Unmarshal(rawVersion, &existingVersion)
		}
		if strings.TrimSpace(existingVersion) == "" {
			versionJSON, err := common.Marshal(awsBedrockAnthropicVersion)
			if err != nil {
				return nil, fmt.Errorf("marshal aws anthropic_version fail: %w", err)
			}
			data["anthropic_version"] = versionJSON
		}

		var mergedBetas []string
		seenBetas := make(map[string]struct{})
		appendBeta := func(beta string) {
			beta = strings.TrimSpace(beta)
			if beta == "" {
				return
			}
			if _, exists := seenBetas[beta]; exists {
				return
			}
			seenBetas[beta] = struct{}{}
			mergedBetas = append(mergedBetas, beta)
		}
		if rawBetas, ok := data["anthropic_beta"]; ok && len(rawBetas) > 0 && string(rawBetas) != "null" {
			var bodyBetas []string
			if err := common.Unmarshal(rawBetas, &bodyBetas); err == nil {
				for _, beta := range bodyBetas {
					appendBeta(beta)
				}
			}
		}
		for _, headerVal := range requestHeader.Values("anthropic-beta") {
			for beta := range strings.SplitSeq(headerVal, ",") {
				appendBeta(beta)
			}
		}
		if len(mergedBetas) > 0 {
			betaJSON, err := common.Marshal(mergedBetas)
			if err != nil {
				return nil, fmt.Errorf("marshal aws anthropic_beta fail: %w", err)
			}
			data["anthropic_beta"] = betaJSON
		}

		return common.Marshal(data)
	}
	return common.Marshal(awsClaudeReq)
}

func getAwsRegionPrefix(awsRegionId string) string {
	parts := strings.Split(awsRegionId, "-")
	regionPrefix := ""
	if len(parts) > 0 {
		regionPrefix = parts[0]
	}
	return regionPrefix
}

func awsModelCanCrossRegion(awsModelId, awsRegionPrefix string) bool {
	regionSet, exists := awsModelCanCrossRegionMap[awsModelId]
	return exists && regionSet[awsRegionPrefix]
}

func awsModelCrossRegion(awsModelId, awsRegionPrefix string) string {
	modelPrefix, find := awsRegionCrossModelPrefixMap[awsRegionPrefix]
	if !find {
		return awsModelId
	}
	return modelPrefix + "." + awsModelId
}

func getAwsModelID(requestModel string) string {
	if awsModelIDName, ok := awsModelIDMap[requestModel]; ok {
		return awsModelIDName
	}
	return requestModel
}

func awsHandler(c *gin.Context, info *relaycommon.RelayInfo, a *Adaptor) (*types.NewAPIError, *dto.Usage) {
	invokeInput, ok := a.AwsReq.(*bedrockruntime.InvokeModelInput)
	if !ok || invokeInput == nil {
		return types.NewError(fmt.Errorf("unexpected AWS invoke request type %T", a.AwsReq), types.ErrorCodeBadRequestBody), nil
	}

	detachInfo := info
	if info != nil && info.IsStream && !info.IsChannelTest {
		infoCopy := *info
		infoCopy.IsStream = false
		detachInfo = &infoCopy
	}
	upstreamCtx, cancel, cancelErr := channel.DetachedNonStreamContext(c, detachInfo, 0)
	if cancelErr != nil {
		return cancelErr, nil
	}
	defer cancel()
	if detachInfo == nil || detachInfo.IsStream || detachInfo.IsChannelTest {
		var invokeCancel context.CancelFunc
		upstreamCtx, invokeCancel = newAwsInvokeContext(upstreamCtx)
		defer invokeCancel()
	}

	awsResp, err := a.AwsClient.InvokeModel(upstreamCtx, invokeInput)
	if err != nil {
		return newAwsInvokeError(upstreamCtx, err, "InvokeModel"), nil
	}

	claudeInfo := &claude.ClaudeResponseInfo{
		ResponseId:   helper.GetResponseID(c),
		Created:      common.GetTimestamp(),
		Model:        info.UpstreamModelName,
		ResponseText: strings.Builder{},
		Usage:        &dto.Usage{},
	}

	// 复制上游 Content-Type 到客户端响应头
	if awsResp.ContentType != nil && *awsResp.ContentType != "" {
		c.Writer.Header().Set("Content-Type", *awsResp.ContentType)
	}

	handlerErr := claude.HandleClaudeResponseData(c, info, claudeInfo, nil, awsResp.Body)
	if handlerErr != nil {
		return handlerErr, nil
	}
	return nil, claudeInfo.Usage
}

func awsStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, a *Adaptor) (*types.NewAPIError, *dto.Usage) {
	defer helper.StopStreamKeepAlive(c)
	if info != nil && info.StreamStatus == nil {
		info.StreamStatus = relaycommon.NewStreamStatus()
	}
	info.StreamStatus.RequireTerminal()
	requestContext := c.Request.Context()
	ctx, cancel := newAwsInvokeContext(requestContext)
	defer cancel()

	streamInput, ok := a.AwsReq.(*bedrockruntime.InvokeModelWithResponseStreamInput)
	if !ok || streamInput == nil {
		return types.NewError(fmt.Errorf("unexpected AWS stream request type %T", a.AwsReq), types.ErrorCodeBadRequestBody), nil
	}
	awsResp, err := a.AwsClient.InvokeModelWithResponseStream(ctx, streamInput)
	if err != nil {
		return newAwsInvokeError(requestContext, err, "InvokeModelWithResponseStream"), nil
	}
	stream := awsResp.GetStream()
	defer stream.Close()

	claudeInfo := &claude.ClaudeResponseInfo{
		ResponseId:   helper.GetResponseID(c),
		Created:      common.GetTimestamp(),
		Model:        info.UpstreamModelName,
		ResponseText: strings.Builder{},
		Usage:        &dto.Usage{},
	}

	events := stream.Events()
	receivedChunk := false
	streamHeadersSet := false
	idleTimeout := time.Duration(constant.StreamingTimeout) * time.Second
	if idleTimeout <= 0 {
		idleTimeout = 300 * time.Second
	}
	idleTimer := time.NewTimer(idleTimeout)
	defer idleTimer.Stop()
	var idleErr error
streamLoop:
	for {
		select {
		case <-ctx.Done():
			break streamLoop
		case <-idleTimer.C:
			idleErr = fmt.Errorf("AWS event stream idle timeout after %s", idleTimeout)
			if info != nil && info.StreamStatus != nil {
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonTimeout, idleErr)
			}
			cancel()
			break streamLoop
		case event, ok := <-events:
			if !ok {
				break streamLoop
			}
			if !idleTimer.Stop() {
				select {
				case <-idleTimer.C:
				default:
				}
			}
			idleTimer.Reset(idleTimeout)
			if ctx.Err() != nil {
				break streamLoop
			}

			switch v := event.(type) {
			case *bedrockruntimeTypes.ResponseStreamMemberChunk:
				receivedChunk = true
				info.SetFirstResponseTime()
				if !streamHeadersSet {
					helper.StopStreamKeepAlive(c)
					helper.SetEventStreamHeaders(c)
					streamHeadersSet = true
				}
				respErr := claude.HandleStreamResponseData(c, info, claudeInfo, string(v.Value.Bytes))
				if respErr != nil {
					info.StreamStatus.MarkFailed(string(respErr.GetErrorCode()), respErr.ToOpenAIError().Type, respErr.StatusCode, respErr.Error())
					if !info.TrafficFirstOutputTime.IsZero() && (helper.HasWrittenStreamPayload(c) || info.SendResponseCount > 0) {
						service.RecordPostOutputViolationError(info, respErr)
						helper.WriteStreamError(c, info.RelayFormat, respErr)
						common.SysLog(common.LogText("AWS stream error after output written, billing delivered usage: %v", respErr))
						break streamLoop
					}
					return respErr, nil
				}
			case *bedrockruntimeTypes.UnknownUnionMember:
				common.SysError(common.LogText("unknown tag: %v", v.Tag))
				info.StreamStatus.MarkFailed(string(types.ErrorCodeBadResponse), "upstream_error", 0)
				if helper.HasWrittenStreamPayload(c) || (info != nil && info.SendResponseCount > 0) {
					break streamLoop
				}
				return types.NewError(errors.New("unknown response type"), types.ErrorCodeInvalidRequest), nil
			default:
				common.SysError(common.LogText("union is nil or unknown type"))
				info.StreamStatus.MarkFailed(string(types.ErrorCodeBadResponse), "upstream_error", 0)
				if helper.HasWrittenStreamPayload(c) || (info != nil && info.SendResponseCount > 0) {
					break streamLoop
				}
				return types.NewError(errors.New("nil or unknown response type"), types.ErrorCodeInvalidRequest), nil
			}
		}
	}

	_ = stream.Close()
	streamErr := stream.Err()
	ctxErr := ctx.Err()
	switch {
	case errors.Is(requestContext.Err(), context.Canceled):
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, requestContext.Err())
	case ctxErr != nil:
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonTimeout, ctxErr)
	case streamErr != nil:
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonScannerErr, streamErr)
	case info.StreamStatus.ResponseOutcome() == string(relaycommon.ResponseOutcomeCompleted):
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
	default:
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
	}
	if !helper.HasWrittenStreamPayload(c) && (info == nil || info.SendResponseCount == 0) {
		if idleErr != nil {
			return types.NewOpenAIError(idleErr, types.ErrorCodeAwsInvokeError, http.StatusGatewayTimeout), nil
		}
		if streamErr != nil {
			return newAwsInvokeError(requestContext, streamErr, "InvokeModelWithResponseStream"), nil
		}
		if ctxErr != nil {
			return newAwsInvokeError(requestContext, ctxErr, "InvokeModelWithResponseStream"), nil
		}
		if !receivedChunk {
			return types.NewError(errors.New("empty upstream stream response"), types.ErrorCodeBadResponseBody), nil
		}
	} else if idleErr != nil {
		common.SysLog(common.LogText("AWS stream idle timed out after output written, billing delivered usage: %v", idleErr))
	} else if streamErr != nil {
		common.SysLog(common.LogText("AWS stream terminated with error after output written, billing delivered usage: %v", streamErr))
	}
	if info.TrafficFirstOutputTime.IsZero() && !info.PerformanceBusinessRejection && !claude.HasHiddenThinkingOutput(claudeInfo) && !helper.ClientRequestCanceled(c) {
		return helper.EmptyResponse(), nil
	}
	claude.HandleStreamFinalResponse(c, info, claudeInfo)
	return nil, claudeInfo.Usage
}

// Nova模型处理函数
func handleNovaRequest(c *gin.Context, info *relaycommon.RelayInfo, a *Adaptor) (*types.NewAPIError, *dto.Usage) {
	helper.StopStreamKeepAlive(c)

	invokeInput, ok := a.AwsReq.(*bedrockruntime.InvokeModelInput)
	if !ok || invokeInput == nil {
		return types.NewError(fmt.Errorf("unexpected AWS invoke request type %T", a.AwsReq), types.ErrorCodeBadRequestBody), nil
	}

	detachInfo := info
	if info != nil && info.IsStream && !info.IsChannelTest {
		infoCopy := *info
		infoCopy.IsStream = false
		detachInfo = &infoCopy
	}
	upstreamCtx, cancel, cancelErr := channel.DetachedNonStreamContext(c, detachInfo, 0)
	if cancelErr != nil {
		return cancelErr, nil
	}
	defer cancel()
	if detachInfo == nil || detachInfo.IsStream || detachInfo.IsChannelTest {
		var invokeCancel context.CancelFunc
		upstreamCtx, invokeCancel = newAwsInvokeContext(upstreamCtx)
		defer invokeCancel()
	}

	awsResp, err := a.AwsClient.InvokeModel(upstreamCtx, invokeInput)
	if err != nil {
		return newAwsInvokeError(upstreamCtx, err, "InvokeModel"), nil
	}

	// 解析Nova响应
	var novaResp struct {
		StopReason string `json:"stopReason"`
		Output     struct {
			Message struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
		} `json:"output"`
		Usage struct {
			InputTokens  int `json:"inputTokens"`
			OutputTokens int `json:"outputTokens"`
			TotalTokens  int `json:"totalTokens"`
		} `json:"usage"`
	}

	if err := common.Unmarshal(awsResp.Body, &novaResp); err != nil {
		return types.NewError(fmt.Errorf("unmarshal nova response: %w", err), types.ErrorCodeBadResponseBody), nil
	}

	// A tool-only completion can also have no text. Only an explicit
	// content or guardrail decision is a refusal.
	switch novaResp.StopReason {
	case "content_filtered", "guardrail_intervened":
		info.PerformanceBusinessRejection = true
	}
	contentBlocks := novaResp.Output.Message.Content
	content := ""
	if len(contentBlocks) > 0 {
		content = contentBlocks[0].Text
	}

	created := common.GetTimestamp()

	// 构造OpenAI格式响应
	response := dto.OpenAITextResponse{
		Id:      helper.GetResponseID(c),
		Object:  "chat.completion",
		Created: created,
		Model:   info.UpstreamModelName,
		Choices: make([]dto.OpenAITextResponseChoice, 0, 1),
	}
	if len(contentBlocks) > 0 {
		response.Choices = append(response.Choices, dto.OpenAITextResponseChoice{
			Index: 0,
			Message: dto.Message{
				Role:    "assistant",
				Content: content,
			},
			FinishReason: "stop",
		})
	}

	usage := dto.Usage{
		PromptTokens:     max(novaResp.Usage.InputTokens, 0),
		CompletionTokens: max(novaResp.Usage.OutputTokens, 0),
		TotalTokens:      max(novaResp.Usage.TotalTokens, 0),
	}
	if usage.PromptTokens <= 0 && usage.CompletionTokens <= 0 {
		if usage.TotalTokens > 0 {
			usage.PromptTokens = usage.TotalTokens
		} else {
			// 向上游拿不到 usage（拦截/空 content 时常见）就会全零——那等于这次调用免费。
			// 退回本地估算：没有文本可数，只有输入 token。
			usage = *service.ResponseText2Usage(c, content, info.UpstreamModelName, info.GetEstimatePromptTokens())
		}
	} else if usage.TotalTokens <= 0 {
		usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	}
	response.Usage = usage

	if info != nil && info.IsStream {
		helper.StopStreamKeepAlive(c)
		helper.SetEventStreamHeaders(c)
		info.SetFirstResponseTime()
		if len(contentBlocks) > 0 {
			if content != "" {
				info.MarkTrafficOutput(time.Now())
			}
			deltaContent := content
			contentChunk := dto.ChatCompletionsStreamResponse{
				Id:      response.Id,
				Object:  "chat.completion.chunk",
				Created: created,
				Model:   response.Model,
				Choices: []dto.ChatCompletionsStreamResponseChoice{
					{
						Index: 0,
						Delta: dto.ChatCompletionsStreamResponseChoiceDelta{
							Role:    "assistant",
							Content: &deltaContent,
						},
					},
				},
			}
			if writeErr := helper.ObjectData(c, contentChunk); writeErr != nil {
				if info.StreamStatus == nil {
					info.StreamStatus = relaycommon.NewStreamStatus()
				}
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, writeErr)
				return nil, &response.Usage
			}
			info.SendResponseCount++

			finishReason := "stop"
			stopChunk := dto.ChatCompletionsStreamResponse{
				Id:      response.Id,
				Object:  "chat.completion.chunk",
				Created: created,
				Model:   response.Model,
				Choices: []dto.ChatCompletionsStreamResponseChoice{
					{
						Index:        0,
						FinishReason: &finishReason,
					},
				},
				Usage: &response.Usage,
			}
			if writeErr := helper.ObjectData(c, stopChunk); writeErr != nil {
				if info.StreamStatus == nil {
					info.StreamStatus = relaycommon.NewStreamStatus()
				}
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, writeErr)
				return nil, &response.Usage
			}
			info.SendResponseCount++
		} else {
			usageChunk := helper.GenerateFinalUsageResponse(response.Id, created, response.Model, response.Usage)
			if writeErr := helper.ObjectData(c, usageChunk); writeErr != nil {
				if info.StreamStatus == nil {
					info.StreamStatus = relaycommon.NewStreamStatus()
				}
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, writeErr)
				return nil, &response.Usage
			}
			info.SendResponseCount++
		}
		helper.Done(c)
		if info.StreamStatus == nil {
			info.StreamStatus = relaycommon.NewStreamStatus()
		}
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
		info.StreamStatus.MarkCompleted()
		return nil, &response.Usage
	}

	c.JSON(http.StatusOK, response)
	return nil, &response.Usage
}
