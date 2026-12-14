package volcengine

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

type VolcengineTTSRequest struct {
	App     VolcengineTTSApp     `json:"app"`
	User    VolcengineTTSUser    `json:"user"`
	Audio   VolcengineTTSAudio   `json:"audio"`
	Request VolcengineTTSReqInfo `json:"request"`
}

type VolcengineTTSApp struct {
	AppID   string `json:"appid"`
	Token   string `json:"token"`
	Cluster string `json:"cluster"`
}

type VolcengineTTSUser struct {
	UID string `json:"uid"`
}

type VolcengineTTSAudio struct {
	VoiceType        string  `json:"voice_type"`
	Encoding         string  `json:"encoding"`
	SpeedRatio       float64 `json:"speed_ratio"`
	Rate             int     `json:"rate"`
	Bitrate          int     `json:"bitrate,omitempty"`
	LoudnessRatio    float64 `json:"loudness_ratio,omitempty"`
	EnableEmotion    bool    `json:"enable_emotion,omitempty"`
	Emotion          string  `json:"emotion,omitempty"`
	EmotionScale     float64 `json:"emotion_scale,omitempty"`
	ExplicitLanguage string  `json:"explicit_language,omitempty"`
	ContextLanguage  string  `json:"context_language,omitempty"`
}

type VolcengineTTSReqInfo struct {
	ReqID           string                   `json:"reqid"`
	Text            string                   `json:"text"`
	Operation       string                   `json:"operation"`
	Model           string                   `json:"model,omitempty"`
	TextType        string                   `json:"text_type,omitempty"`
	SilenceDuration float64                  `json:"silence_duration,omitempty"`
	WithTimestamp   interface{}              `json:"with_timestamp,omitempty"`
	ExtraParam      *VolcengineTTSExtraParam `json:"extra_param,omitempty"`
}

type VolcengineTTSExtraParam struct {
	DisableMarkdownFilter      bool                      `json:"disable_markdown_filter,omitempty"`
	EnableLatexTn              bool                      `json:"enable_latex_tn,omitempty"`
	MuteCutThreshold           string                    `json:"mute_cut_threshold,omitempty"`
	MuteCutRemainMs            string                    `json:"mute_cut_remain_ms,omitempty"`
	DisableEmojiFilter         bool                      `json:"disable_emoji_filter,omitempty"`
	UnsupportedCharRatioThresh float64                   `json:"unsupported_char_ratio_thresh,omitempty"`
	AigcWatermark              bool                      `json:"aigc_watermark,omitempty"`
	CacheConfig                *VolcengineTTSCacheConfig `json:"cache_config,omitempty"`
}

type VolcengineTTSCacheConfig struct {
	TextType int  `json:"text_type,omitempty"`
	UseCache bool `json:"use_cache,omitempty"`
}

type VolcengineTTSResponse struct {
	ReqID    string                     `json:"reqid"`
	Code     int                        `json:"code"`
	Message  string                     `json:"message"`
	Sequence int                        `json:"sequence"`
	Data     string                     `json:"data"`
	Addition *VolcengineTTSAdditionInfo `json:"addition,omitempty"`
}

type VolcengineTTSAdditionInfo struct {
	Duration string `json:"duration"`
}

var openAIToVolcengineVoiceMap = map[string]string{
	"alloy":   "zh_male_M392_conversation_wvae_bigtts",
	"echo":    "zh_male_wenhao_mars_bigtts",
	"fable":   "zh_female_tianmei_mars_bigtts",
	"onyx":    "zh_male_zhibei_mars_bigtts",
	"nova":    "zh_female_shuangkuaisisi_mars_bigtts",
	"shimmer": "zh_female_cancan_mars_bigtts",
}

var responseFormatToEncodingMap = map[string]string{
	"mp3":      "mp3",
	"opus":     "ogg_opus",
	"ogg_opus": "ogg_opus",
	"aac":      "mp3",
	"flac":     "mp3",
	"wav":      "wav",
	"pcm":      "pcm",
}

func parseVolcengineAuth(apiKey string) (appID, token string, err error) {
	parts := strings.Split(apiKey, "|")
	if len(parts) != 2 {
		return "", "", errors.New("invalid api key format, expected: appid|access_token")
	}
	return parts[0], parts[1], nil
}

func mapVoiceType(openAIVoice string) string {
	if voice, ok := openAIToVolcengineVoiceMap[openAIVoice]; ok {
		return voice
	}
	return openAIVoice
}

func mapEncoding(responseFormat string) string {
	if encoding, ok := responseFormatToEncodingMap[responseFormat]; ok {
		return encoding
	}
	return "mp3"
}

func getContentTypeByEncoding(encoding string) string {
	contentTypeMap := map[string]string{
		"mp3":      "audio/mpeg",
		"ogg_opus": "audio/ogg",
		"wav":      "audio/wav",
		"pcm":      "audio/pcm",
	}
	if ct, ok := contentTypeMap[encoding]; ok {
		return ct
	}
	return "application/octet-stream"
}

func handleTTSResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo, encoding string) (usage any, err *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		return nil, types.NewErrorWithStatusCode(
			errors.New("volcengine returned empty response"),
			types.ErrorCodeBadResponse,
			http.StatusBadGateway,
		)
	}
	defer service.CloseResponseBodyGracefully(resp)
	body, readErr := helper.ReadResponseBody(c, resp, types.ErrorCodeReadResponseBodyFailed)
	if readErr != nil {
		return nil, readErr
	}

	var volcResp VolcengineTTSResponse
	if unmarshalErr := common.Unmarshal(body, &volcResp); unmarshalErr != nil {
		return nil, types.NewErrorWithStatusCode(
			errors.New("failed to parse volcengine response"),
			types.ErrorCodeBadResponseBody,
			http.StatusInternalServerError,
		)
	}

	if volcResp.Code != 3000 {
		return nil, types.NewErrorWithStatusCode(
			errors.New(volcResp.Message),
			types.ErrorCodeBadResponse,
			http.StatusBadRequest,
		)
	}

	audioData, decodeErr := base64.StdEncoding.DecodeString(volcResp.Data)
	if decodeErr != nil {
		return nil, types.NewErrorWithStatusCode(
			errors.New("failed to decode audio data"),
			types.ErrorCodeBadResponseBody,
			http.StatusInternalServerError,
		)
	}
	if len(audioData) == 0 {
		return nil, types.NewErrorWithStatusCode(
			errors.New("empty audio response from volcengine"),
			types.ErrorCodeEmptyResponse,
			http.StatusInternalServerError,
		)
	}

	contentType := getContentTypeByEncoding(encoding)
	c.Header("Content-Type", contentType)
	c.Data(http.StatusOK, contentType, audioData)

	usage = &dto.Usage{
		PromptTokens:     info.GetEstimatePromptTokens(),
		CompletionTokens: 0,
		TotalTokens:      info.GetEstimatePromptTokens(),
	}

	return usage, nil
}

func generateRequestID() string {
	return uuid.New().String()
}

func handleTTSWebSocketResponse(c *gin.Context, requestURL string, volcRequest VolcengineTTSRequest, info *relaycommon.RelayInfo, encoding string) (usage any, err *types.NewAPIError) {
	_, token, parseErr := parseVolcengineAuth(info.ApiKey)
	if parseErr != nil {
		return nil, types.NewErrorWithStatusCode(
			parseErr,
			types.ErrorCodeChannelInvalidKey,
			http.StatusUnauthorized,
		)
	}

	header := http.Header{}
	header.Set("Authorization", fmt.Sprintf("Bearer;%s", token))
	headerOverride, overrideErr := channel.ResolveHeaderOverride(info, c)
	if overrideErr != nil {
		return nil, types.NewError(overrideErr, types.ErrorCodeChannelHeaderOverrideInvalid)
	}
	for key, value := range headerOverride {
		if relaycommon.IsBlockedOverrideHeader(key) {
			continue
		}
		header.Set(key, value)
	}

	transport, transportErr := service.NewRelayTransportWithProxySettings(info.ChannelSetting.Proxy, info.ChannelSetting)
	if transportErr != nil {
		safeTransportErr := common.SanitizeOutboundError(transportErr, info.ApiKey, info.ChannelSetting.Proxy)
		return nil, types.NewErrorWithStatusCode(
			fmt.Errorf("failed to configure websocket proxy: %w", safeTransportErr),
			types.ErrorCodeDoRequestFailed,
			http.StatusBadGateway,
			types.ErrOptionWithHideErrMsg("volcengine tts websocket dial failed"),
		)
	}
	dialer := &websocket.Dialer{
		HandshakeTimeout: 30 * time.Second,
		Proxy:            transport.Proxy,
		NetDialContext:   transport.DialContext,
		TLSClientConfig:  transport.TLSClientConfig,
	}
	reqCtx := c.Request.Context()
	if reqCtx.Err() != nil {
		return nil, types.NewError(reqCtx.Err(), types.ErrorCodeRequestCancelled, types.ErrOptionWithStatusCode(499), types.ErrOptionWithSkipRetry())
	}
	dialCtx, dialCancel := context.WithTimeout(reqCtx, 30*time.Second)
	defer dialCancel()

	conn, resp, dialErr := dialer.DialContext(dialCtx, requestURL, header)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if dialErr != nil {
		if reqCtx.Err() != nil {
			return nil, types.NewError(reqCtx.Err(), types.ErrorCodeRequestCancelled, types.ErrOptionWithStatusCode(499), types.ErrOptionWithSkipRetry())
		}
		safeDialErr := common.SanitizeOutboundError(dialErr, info.ApiKey, info.ChannelSetting.Proxy)
		if resp != nil {
			statusCode := http.StatusBadGateway
			opts := []types.NewAPIErrorOptions{
				types.ErrOptionWithHideErrMsg("volcengine tts websocket dial failed"),
			}
			if resp.StatusCode >= http.StatusBadRequest && resp.StatusCode <= 599 {
				statusCode = resp.StatusCode
				if resp.StatusCode < http.StatusInternalServerError &&
					resp.StatusCode != http.StatusUnauthorized &&
					resp.StatusCode != http.StatusPaymentRequired &&
					resp.StatusCode != http.StatusForbidden &&
					resp.StatusCode != http.StatusTooManyRequests {
					opts = append(opts, types.ErrOptionWithSkipRetry())
				}
			}
			return nil, types.NewErrorWithStatusCode(
				fmt.Errorf("failed to connect to websocket: %w, status: %d", safeDialErr, resp.StatusCode),
				types.ErrorCodeBadResponseStatusCode,
				statusCode,
				opts...,
			)
		}
		return nil, types.NewErrorWithStatusCode(
			fmt.Errorf("failed to connect to websocket: %w", safeDialErr),
			types.ErrorCodeBadResponseStatusCode,
			http.StatusBadGateway,
			types.ErrOptionWithHideErrMsg("volcengine tts websocket dial failed"),
		)
	}
	defer conn.Close()
	maxMB := constant.MaxRequestBodyMB
	if maxMB <= 0 {
		maxMB = 128
	}
	conn.SetReadLimit(int64(maxMB) << 20)

	payload, marshalErr := common.Marshal(volcRequest)
	if marshalErr != nil {
		return nil, types.NewErrorWithStatusCode(
			fmt.Errorf("failed to marshal request: %w", marshalErr),
			types.ErrorCodeBadRequestBody,
			http.StatusInternalServerError,
		)
	}

	if reqCtx.Err() != nil {
		return nil, types.NewError(reqCtx.Err(), types.ErrorCodeRequestCancelled, types.ErrOptionWithStatusCode(499), types.ErrOptionWithSkipRetry())
	}

	// R2-P1-08: Volcengine WS TTS submits the full synthesis text in one
	// FullClientRequest frame (upstream bills the whole text immediately), even
	// though ConvertAudioRequest sets info.IsStream=true to select the WS path.
	// Check client cancellation right before dispatch, then detach non-test
	// requests from client disconnect so upstream synthesis finishes and settles.
	detached := info != nil && !info.IsChannelTest
	detachInfo := info
	if detached {
		infoCopy := *info
		infoCopy.IsStream = false
		detachInfo = &infoCopy
	}
	upstreamCtx, upstreamCancel, cancelErr := channel.DetachedNonStreamContext(c, detachInfo, 0)
	if cancelErr != nil {
		return nil, cancelErr
	}
	defer upstreamCancel()

	stopCancel := context.AfterFunc(upstreamCtx, func() { _ = conn.Close() })
	defer stopCancel()

	if sendErr := FullClientRequest(conn, payload); sendErr != nil {
		if errors.Is(upstreamCtx.Err(), context.Canceled) {
			return nil, types.NewError(upstreamCtx.Err(), types.ErrorCodeRequestCancelled, types.ErrOptionWithStatusCode(499), types.ErrOptionWithSkipRetry())
		}
		return nil, types.NewErrorWithStatusCode(
			fmt.Errorf("failed to send request: %w", sendErr),
			types.ErrorCodeBadRequestBody,
			http.StatusInternalServerError,
		)
	}

	contentType := getContentTypeByEncoding(encoding)

	readTimeout := 2 * time.Minute
	if common.RelayTimeout > 0 {
		readTimeout = time.Duration(common.RelayTimeout) * time.Second
	}
	clientCanceledError := func(fallback error) *types.NewAPIError {
		cancelErr := upstreamCtx.Err()
		if cancelErr == nil {
			cancelErr = reqCtx.Err()
		}
		if cancelErr == nil {
			cancelErr = fallback
		}
		if cancelErr == nil {
			cancelErr = errors.New("client closed request")
		}
		return types.NewError(cancelErr, types.ErrorCodeRequestCancelled, types.ErrOptionWithStatusCode(499), types.ErrOptionWithSkipRetry())
	}

	info.StreamStatus = relaycommon.NewStreamStatus()
	info.StreamStatus.RequireTerminal()
	headersWritten := false
	wroteAudio := false
	receivedAudio := false
	clientWriteFailed := false
	for {
		_ = conn.SetReadDeadline(time.Now().Add(readTimeout))
		msg, recvErr := ReceiveMessage(conn)
		if recvErr != nil {
			if reqCtx.Err() != nil {
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, reqCtx.Err())
			} else {
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonScannerErr, recvErr)
				info.StreamStatus.MarkFailed("missing_audio_terminal", "upstream_error", 0)
			}
			if receivedAudio {
				break
			}
			if errors.Is(upstreamCtx.Err(), context.Canceled) {
				return nil, clientCanceledError(recvErr)
			}
			if websocket.IsCloseError(recvErr, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
				break
			}
			return nil, types.NewErrorWithStatusCode(
				fmt.Errorf("failed to receive message: %w", recvErr),
				types.ErrorCodeBadResponse,
				http.StatusInternalServerError,
			)
		}

		switch msg.MsgType {
		case MsgTypeError:
			info.StreamStatus.MarkFailed(fmt.Sprint(msg.ErrorCode), "upstream_error", 0)
			info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonHandlerStop, nil)
			if receivedAudio {
				return &dto.Usage{
					PromptTokens:     info.GetEstimatePromptTokens(),
					CompletionTokens: 0,
					TotalTokens:      info.GetEstimatePromptTokens(),
				}, nil
			}
			if errors.Is(upstreamCtx.Err(), context.Canceled) {
				return nil, clientCanceledError(nil)
			}
			return nil, types.NewErrorWithStatusCode(
				fmt.Errorf("received error from server: code=%d, %s", msg.ErrorCode, string(msg.Payload)),
				types.ErrorCodeBadResponse,
				http.StatusBadRequest,
			)
		case MsgTypeFrontEndResultServer:
			continue
		case MsgTypeAudioOnlyServer:
			if len(msg.Payload) > 0 {
				info.MarkTrafficOutput(time.Now())
				receivedAudio = true
				if !clientWriteFailed && helper.ClientRequestCanceled(c) {
					info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, reqCtx.Err())
					if detached {
						logger.LogWarn(c, common.LogText("volcengine TTS client disconnected after upstream dispatch, continuing upstream read to settle billing"))
						clientWriteFailed = true
					} else if !wroteAudio {
						return nil, clientCanceledError(nil)
					}
				}
				if !clientWriteFailed {
					if !headersWritten {
						helper.StopStreamKeepAlive(c)
						c.Header("Content-Type", contentType)
						c.Header("Transfer-Encoding", "chunked")
						c.Status(http.StatusOK)
						headersWritten = true
					}
					if _, writeErr := c.Writer.Write(msg.Payload); writeErr != nil {
						info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, writeErr)
						if detached {
							logger.LogWarn(c, common.LogText("volcengine TTS client write failed after upstream dispatch, continuing upstream read to settle billing: %v", writeErr))
							clientWriteFailed = true
						} else if wroteAudio {
							return &dto.Usage{
								PromptTokens:     info.GetEstimatePromptTokens(),
								CompletionTokens: 0,
								TotalTokens:      info.GetEstimatePromptTokens(),
							}, nil
						} else if helper.ClientRequestCanceled(c) {
							return nil, clientCanceledError(writeErr)
						} else {
							return nil, types.NewErrorWithStatusCode(
								fmt.Errorf("failed to write audio data: %w", writeErr),
								types.ErrorCodeBadResponse,
								http.StatusInternalServerError,
							)
						}
					} else {
						wroteAudio = true
						helper.MarkStreamPayloadWritten(c)
						if info != nil {
							info.SendResponseCount++
						}
						c.Writer.Flush()
					}
				}
			}

			if msg.Sequence < 0 {
				if !receivedAudio {
					break
				}
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
				info.StreamStatus.MarkCompleted()
				usage = &dto.Usage{
					PromptTokens:     info.GetEstimatePromptTokens(),
					CompletionTokens: 0,
					TotalTokens:      info.GetEstimatePromptTokens(),
				}
				return usage, nil
			}
		default:
			continue
		}
	}

	if !receivedAudio {
		if errors.Is(upstreamCtx.Err(), context.Canceled) {
			return nil, clientCanceledError(nil)
		}
		return nil, types.NewErrorWithStatusCode(
			errors.New("empty audio response from volcengine"),
			types.ErrorCodeEmptyResponse,
			http.StatusInternalServerError,
		)
	}

	usage = &dto.Usage{
		PromptTokens:     info.GetEstimatePromptTokens(),
		CompletionTokens: 0,
		TotalTokens:      info.GetEstimatePromptTokens(),
	}
	return usage, nil
}
