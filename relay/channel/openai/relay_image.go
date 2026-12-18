package openai

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// OpenaiImageHandler handles non-streaming OpenAI image responses
// (generations/edits), returning the parsed usage for billing.
func OpenaiImageHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	responseBody, apiErr := helper.ReadResponseBody(c, resp, types.ErrorCodeReadResponseBodyFailed)
	if apiErr != nil {
		return nil, apiErr
	}

	if oaiErr, statusCode := ExtractEmbeddedOpenAIError(responseBody, upstreamErrorFallbackStatus(resp)); oaiErr != nil {
		return nil, types.WithOpenAIError(*oaiErr, statusCode)
	}

	var usageResp dto.SimpleResponse
	err := common.Unmarshal(responseBody, &usageResp)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	normalizeOpenAIUsage(&usageResp.Usage)
	applyUsagePostProcessing(info, &usageResp.Usage, responseBody)

	imageCount := openaiImageResponseCount(responseBody)
	if imageCount == 0 {
		return nil, types.NewError(errors.New("empty image response"), types.ErrorCodeEmptyResponse)
	}
	info.UpdateImageCount(imageCount)

	// 写入新的 response body
	service.IOCopyBytesGracefully(c, resp, responseBody)

	return &usageResp.Usage, nil
}

// openaiImageResponseCount counts billable images in an OpenAI-format image
// response body. An object-shaped data is one image when it carries url or
// b64_json. For arrays the count is the larger of the url-bearing and the
// b64_json-bearing entry counts: a standard response uses one response_format
// so this equals the entry count, an upstream that splits one image into a url
// entry and a b64_json entry bills once, and entries without any image payload
// bill nothing. A zero result leaves the requested quantity in place because
// UpdateImageCount ignores non-positive counts.
func openaiImageResponseCount(responseBody []byte) int64 {
	data := gjson.GetBytes(responseBody, "data")
	if !data.Exists() {
		data = gjson.GetBytes(responseBody, "images")
	}
	if data.IsObject() {
		if openaiImageDataHasField(data, "url") || openaiImageDataHasField(data, "b64_json") {
			return 1
		}
		return 0
	}
	if !data.IsArray() {
		return 0
	}
	var urls, b64s int64
	data.ForEach(func(_, item gjson.Result) bool {
		if openaiImageDataHasField(item, "url") {
			urls++
		}
		if openaiImageDataHasField(item, "b64_json") {
			b64s++
		}
		return true
	})
	return max(urls, b64s)
}

// openaiImageDataHasField reports whether an image data entry carries a
// non-empty string value for field.
func openaiImageDataHasField(item gjson.Result, field string) bool {
	value := item.Get(field)
	return value.Type == gjson.String && strings.TrimSpace(value.Str) != ""
}

// normalizeOpenAIUsage maps the OpenAI Images usage shape (input_tokens /
// output_tokens / input_tokens_details / output_tokens_details) onto the
// canonical prompt/completion fields. It is used only on the OpenAI image
// relay paths (generations/edits, streaming and non-streaming): the image
// API never returns prompt_tokens / completion_tokens, so the overwrite (=)
// semantics here are equivalent to the previous additive (+=) behavior while
// avoiding any future double-counting if both field sets are ever populated.
// Do not reuse this on chat/embedding paths without revisiting the overwrite
// semantics.
func normalizeOpenAIUsage(usage *dto.Usage) {
	if usage == nil {
		return
	}
	clampNonNegativeUsage(usage)
	if usage.InputTokens > 0 {
		usage.PromptTokens = usage.InputTokens
	}
	if usage.OutputTokens > 0 {
		usage.CompletionTokens = usage.OutputTokens
	}
	if usage.InputTokensDetails != nil {
		usage.PromptTokensDetails = usage.InputTokensDetails.Clone()
	}
	if usage.OutputTokensDetails != nil {
		usage.CompletionTokenDetails = *usage.OutputTokensDetails
	}
	clampNonNegativeUsage(usage)
	if usage.PromptTokens <= 0 && usage.CompletionTokens <= 0 && usage.TotalTokens > 0 {
		usage.PromptTokens = usage.TotalTokens
	}
	if usage.TotalTokens <= 0 {
		usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	}
}

func OpenaiImageStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		logger.LogError(c, common.LogText("invalid image stream response"))
		return nil, types.NewOpenAIError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}

	contentType := strings.ToLower(resp.Header.Get("Content-Type"))
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return OpenaiImageHandler(c, info, resp)
	}
	if !strings.Contains(contentType, "text/event-stream") {
		return openaiImageJSONAsStreamHandler(c, info, resp)
	}
	// Reuse the shared streaming engine (helper.StreamScannerHandler) so the
	// image streaming path gets the same ping keepalive, streaming-timeout
	// watchdog, client-disconnect detection, panic recovery and goroutine
	// cleanup as every other relay stream. The scanner delivers only the
	// "data:" payload, so the SSE "event:" line is rebuilt from the JSON "type"
	// field (real OpenAI image events keep event == type).
	usage := &dto.Usage{}
	var lastStreamData []byte
	var completedImages int64
	var streamErr *types.NewAPIError
	var lastErrorEventErr *types.NewAPIError
	clientWriteFailed := helper.ClientRequestCanceled(c)
	detachDrain := info != nil && !info.IsChannelTest
	scanFn := helper.StreamScannerHandler
	if detachDrain {
		scanFn = helper.StreamScannerHandlerDetached
	}

	scanFn(c, resp, info, func(data string, sr *helper.StreamResult) {
		raw := common.StringToByteSlice(data)
		lastStreamData = raw
		var chunk struct {
			Type  string          `json:"type"`
			Error json.RawMessage `json:"error"`
			Usage json.RawMessage `json:"usage"`
		}
		if err := common.Unmarshal(raw, &chunk); err == nil {
			payloadType := strings.ToLower(strings.TrimSpace(chunk.Type))
			_, hasError := isNonEmptyOpenAIImageErrorRaw(chunk.Error)
			if payloadType == "error" || payloadType == "upstream_error" || hasError {
				errMsg := extractOpenAIImageStreamErrorMessage(raw)
				eventErr := buildOpenAIImageStreamError(raw, errMsg)
				lastErrorEventErr = eventErr
				if !helper.HasWrittenStreamPayload(c) && (info == nil || info.SendResponseCount == 0) && completedImages == 0 && !service.ValidUsage(usage) {
					streamErr = eventErr
					sr.Stop(streamErr)
				} else {
					sr.Error(eventErr)
				}
				// Code-only refusals have the same meaning before and after delivery.
				// Keep the existing client error and retry behavior.
				code := gjson.Get(data, "error.code").String()
				if code == "" {
					code = gjson.Get(data, "code").String()
				}
				if code != "" {
					info.StreamStatus.MarkFailed(code, "", 0, errMsg)
				}
				if streamErr != nil {
					return
				}
			}
			if len(chunk.Usage) > 0 && string(bytes.TrimSpace(chunk.Usage)) != "null" {
				var parsedUsage dto.Usage
				if usageErr := common.Unmarshal(chunk.Usage, &parsedUsage); usageErr == nil {
					normalizeOpenAIUsage(&parsedUsage)
					if service.ValidUsage(&parsedUsage) {
						usage = &parsedUsage
					}
				}
			}
			if strings.TrimSpace(gjson.Get(data, "b64_json").Str) != "" || strings.TrimSpace(gjson.Get(data, "url").Str) != "" {
				info.MarkTrafficOutput(sr.ReceivedAt)
				if payloadType == "image_generation.completed" || payloadType == "image_edit.completed" {
					completedImages++
				}
			}
		}
		if !clientWriteFailed && helper.ClientRequestCanceled(c) {
			clientWriteFailed = true
		}
		if clientWriteFailed {
			if !detachDrain {
				sr.Stop(errors.New("client closed request"))
			}
			return
		}
		if err := writeOpenaiImageStreamChunk(c, raw, chunk.Type); err != nil {
			clientWriteFailed = true
			if !detachDrain {
				sr.Stop(err)
			}
			return
		}
		if info != nil {
			info.SendResponseCount++
		}
	})

	info.StreamStatus.RequireTerminal()
	if clientWriteFailed {
		info.StreamStatus.MarkCancelled()
	} else if completedImages > 0 {
		info.StreamStatus.MarkCompleted()
	}
	if streamErr != nil {
		return nil, streamErr
	}

	// Usage and revised prompts alone do not prove image delivery. A client
	// disconnect still drains and settles on EOF without an explicit terminal,
	// unless upstream returned an explicit error event or [DONE] with zero
	// completed images (R17-04).
	clientGone := clientWriteFailed || info.StreamStatus.EndReason == relaycommon.StreamEndReasonClientGone || helper.ClientRequestCanceled(c)
	upstreamFinished := info.StreamStatus != nil && (info.StreamStatus.EndReason == relaycommon.StreamEndReasonDone ||
		info.StreamStatus.EndReason == relaycommon.StreamEndReasonEOF)
	upstreamDone := info.StreamStatus != nil && info.StreamStatus.EndReason == relaycommon.StreamEndReasonDone
	if completedImages == 0 {
		if lastErrorEventErr != nil {
			return nil, lastErrorEventErr
		}
		if !clientGone || upstreamDone {
			return nil, types.NewOpenAIError(errors.New("empty upstream image stream response"), types.ErrorCodeEmptyResponse, http.StatusBadGateway)
		}
	}

	// StreamScannerHandler consumes the upstream [DONE]; re-emit it so the
	// client still receives a terminal data: [DONE].
	if !clientGone && info.StreamStatus != nil && info.StreamStatus.EndReason == relaycommon.StreamEndReasonDone {
		helper.Done(c)
	}

	applyUsagePostProcessing(info, usage, lastStreamData)
	// For token-billed image models (e.g. gpt-image-2*), if the client disconnected
	// and upstream still ended without reporting usage, fall back to the request's
	// pre-consume token estimates instead of collapsing to 1 prompt token (R12-P1-02).
	perImageBilling := info != nil && (info.PriceData.UsePrice || (info.TieredBillingSnapshot != nil && info.TieredBillingSnapshot.EstimatedImageCount != nil))
	if clientGone && !perImageBilling && !service.ValidUsage(usage) && info != nil {
		if estPrompt := info.GetEstimatePromptTokens(); estPrompt > usage.PromptTokens {
			usage.PromptTokens = estPrompt
		}
		if info.TieredBillingSnapshot != nil {
			if info.TieredBillingSnapshot.EstimatedPromptTokens > usage.PromptTokens {
				usage.PromptTokens = info.TieredBillingSnapshot.EstimatedPromptTokens
			}
			if info.TieredBillingSnapshot.EstimatedCompletionTokens > usage.CompletionTokens {
				usage.CompletionTokens = info.TieredBillingSnapshot.EstimatedCompletionTokens
			}
		}
		usage.TotalTokens = max(usage.TotalTokens, usage.PromptTokens+usage.CompletionTokens)
	}
	// Only trust completedImages when upstream finished the stream (done/eof) with
	// at least one completed image on clientGone. On premature aborts the counter
	// undercounts what upstream generated, so keep the requested n unless completed
	// events exceed it.
	if info.StreamStatus != nil {
		if (upstreamFinished && (!clientGone || completedImages > 0)) || completedImages > int64(info.RequestedImageCount()) {
			info.UpdateImageCount(completedImages)
		}
	}
	if lastErrorEventErr != nil {
		service.RecordPostOutputViolationError(info, lastErrorEventErr)
	}
	return usage, nil
}

// writeOpenaiImageStreamChunk rebuilds the SSE frame for an image stream chunk:
// it emits an "event:" line derived from the already-parsed JSON "type" field
// (when present) followed by the verbatim "data:" payload, mirroring
// helper.ResponseChunkData.
func writeOpenaiImageStreamChunk(c *gin.Context, data []byte, chunkType string) error {
	if eventName := strings.TrimSpace(chunkType); eventName != "" {
		return helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: eventName}, string(data))
	}
	return helper.StringData(c, string(data))
}

func isNonEmptyOpenAIImageErrorRaw(raw json.RawMessage) ([]byte, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 ||
		bytes.Equal(trimmed, []byte("null")) ||
		bytes.Equal(trimmed, []byte(`""`)) ||
		bytes.Equal(trimmed, []byte("{}")) {
		return nil, false
	}
	return trimmed, true
}

func extractOpenAIImageStreamErrorMessage(data []byte) string {
	if len(data) == 0 {
		return "upstream image stream returned error event"
	}
	var payload struct {
		Message string          `json:"message"`
		Error   json.RawMessage `json:"error"`
	}
	if err := common.Unmarshal(data, &payload); err != nil {
		return "upstream image stream returned error event"
	}
	if msg := strings.TrimSpace(payload.Message); msg != "" {
		return msg
	}
	if trimmed, ok := isNonEmptyOpenAIImageErrorRaw(payload.Error); ok {
		var nested struct {
			Message string `json:"message"`
		}
		if err := common.Unmarshal(trimmed, &nested); err == nil {
			if msg := strings.TrimSpace(nested.Message); msg != "" {
				return msg
			}
		}
		if msg := strings.TrimSpace(common.JsonRawMessageToString(trimmed)); msg != "" {
			return msg
		}
	}
	return "upstream image stream returned error event"
}

func buildOpenAIImageStreamError(raw []byte, fallbackMsg string) *types.NewAPIError {
	if upstream, status := ExtractEmbeddedOpenAIError(raw, http.StatusBadGateway); upstream != nil {
		if strings.TrimSpace(upstream.Message) == "" {
			upstream.Message = fallbackMsg
		}
		return types.WithOpenAIError(*upstream, status)
	}
	if code := gjson.GetBytes(raw, "code"); code.Exists() {
		status := parseEmbeddedHTTPStatus(gjson.GetBytes(raw, "status_code").Value(), code.Value())
		if status == 0 {
			status = http.StatusBadGateway
		}
		return types.WithOpenAIError(types.OpenAIError{Code: code.Value(), Message: fallbackMsg}, status)
	}
	return types.NewOpenAIError(errors.New(fallbackMsg), types.ErrorCodeBadResponseBody, http.StatusBadGateway)
}

func openaiImageJSONAsStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)
	helper.StopStreamKeepAlive(c)

	responseBody, apiErr := helper.ReadResponseBody(c, resp, types.ErrorCodeReadResponseBodyFailed)
	if apiErr != nil {
		return nil, apiErr
	}

	if oaiErr, statusCode := ExtractEmbeddedOpenAIError(responseBody, upstreamErrorFallbackStatus(resp)); oaiErr != nil {
		return nil, types.WithOpenAIError(*oaiErr, statusCode)
	}

	// Only decode usage/error. Do not Unmarshal data[] into dto.ImageResponse —
	// b64_json values are large and would be copied into Go strings then
	// re-marshaled for each SSE event.
	var usageResp dto.SimpleResponse
	if err := common.Unmarshal(responseBody, &usageResp); err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	normalizeOpenAIUsage(&usageResp.Usage)
	applyUsagePostProcessing(info, &usageResp.Usage, responseBody)

	imageCount := openaiImageResponseCount(responseBody)
	// gjson.Result.Array returns the element list for an array and a single
	// element for an object-shaped data, keeping document-relative indexes so
	// the zero-copy field forwarding below stays valid for both shapes.
	// Entries without url or b64_json carry no image and are not forwarded.
	imagesResult := gjson.GetBytes(responseBody, "data")
	if !imagesResult.Exists() {
		imagesResult = gjson.GetBytes(responseBody, "images")
	}
	var emittableImages []gjson.Result
	for _, image := range imagesResult.Array() {
		if openaiImageDataHasField(image, "url") || openaiImageDataHasField(image, "b64_json") {
			emittableImages = append(emittableImages, image)
		}
	}
	if imageCount == 0 || len(emittableImages) == 0 {
		return nil, types.NewError(errors.New("empty image response"), types.ErrorCodeEmptyResponse)
	}

	validUsage := service.ValidUsage(&usageResp.Usage)
	var usageJSON []byte
	var err error
	if validUsage {
		usageJSON, err = common.Marshal(usageResp.Usage)
		if err != nil {
			return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
	}

	info.UpdateImageCount(imageCount)

	helper.SetEventStreamHeaders(c)
	c.Status(http.StatusOK)

	created := gjson.GetBytes(responseBody, "created").Int()
	if created == 0 {
		created = time.Now().Unix()
	}
	if info != nil {
		info.SetFirstResponseTime()
		if len(emittableImages) > 0 {
			info.MarkTrafficOutput(time.Now())
		}
	}

	emitted := 0
	for _, image := range emittableImages {
		payload := []byte(`{"type":"image_generation.completed"}`)
		payload, err = sjson.SetBytes(payload, "created_at", created)
		if err != nil {
			return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
		if validUsage {
			payload, err = sjson.SetRawBytes(payload, "usage", usageJSON)
			if err != nil {
				return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
			}
		}
		// b64_json goes last: every sjson.Set* reallocates the whole payload,
		// so inserting the large blob after all small fields avoids re-copying
		// multi-MB buffers.
		for _, field := range []string{"url", "revised_prompt", "b64_json"} {
			value := image.Get(field)
			if value.Type != gjson.String || value.Raw == `""` {
				continue
			}
			raw := []byte(value.Raw)
			if value.Index > 0 {
				raw = responseBody[value.Index : value.Index+len(value.Raw)]
			}
			payload, err = sjson.SetRawBytes(payload, field, raw)
			if err != nil {
				return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
			}
		}
		if writeErr := helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: "image_generation.completed"}, string(payload)); writeErr != nil {
			if info != nil && info.StreamStatus != nil {
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, writeErr)
			}
			return &usageResp.Usage, nil
		}
		emitted++
	}
	if err := writeOpenaiImageStreamDone(c); err != nil {
		if info != nil && info.StreamStatus != nil {
			info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, err)
		}
		return &usageResp.Usage, nil
	}
	if info != nil {
		info.ReceivedResponseCount += emitted
		if info.StreamStatus == nil {
			info.StreamStatus = relaycommon.NewStreamStatus()
		}
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
	}
	return &usageResp.Usage, nil
}

func writeOpenaiImageStreamDone(c *gin.Context) error {
	return helper.StringData(c, "[DONE]")
}
