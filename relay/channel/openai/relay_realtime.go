package openai

import (
	"fmt"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

const realtimeWSWriteTimeout = 30 * time.Second
const realtimeWSPingInterval = 30 * time.Second
const realtimeWSDefaultReadIdleTimeout = 300 * time.Second
const realtimeWSCloseDrainTimeout = 2 * time.Second

func realtimeWSReadIdleTimeout() time.Duration {
	if constant.StreamingTimeout > 0 {
		return time.Duration(constant.StreamingTimeout) * time.Second
	}
	return realtimeWSDefaultReadIdleTimeout
}

type realtimeReaderResult struct {
	fromClient bool
	err        error
	closeCode  int
	clientErr  *types.OpenAIError
}

func OpenaiRealtimeHandler(c *gin.Context, info *relaycommon.RelayInfo) (*types.NewAPIError, *dto.RealtimeUsage) {
	if info == nil || info.ClientWs == nil || info.TargetWs == nil {
		return types.NewError(fmt.Errorf("invalid websocket connection"), types.ErrorCodeBadResponse), nil
	}

	info.IsStream = true
	clientConn := info.ClientWs
	targetConn := info.TargetWs
	maxMB := constant.MaxRequestBodyMB
	if maxMB <= 0 {
		maxMB = 128
	}
	readLimit := int64(maxMB) << 20
	clientConn.SetReadLimit(readLimit)
	targetConn.SetReadLimit(readLimit)

	readIdleTimeout := realtimeWSReadIdleTimeout()
	refreshReadDeadline := func(conn *websocket.Conn) {
		_ = conn.SetReadDeadline(time.Now().Add(readIdleTimeout))
	}
	refreshReadDeadline(clientConn)
	refreshReadDeadline(targetConn)
	clientConn.SetPongHandler(func(string) error {
		refreshReadDeadline(clientConn)
		return nil
	})
	targetConn.SetPongHandler(func(string) error {
		refreshReadDeadline(targetConn)
		return nil
	})

	requestDone := c.Request.Context().Done()

	var clientWriteMu sync.Mutex
	var targetWriteMu sync.Mutex
	writeLocked := func(mu *sync.Mutex, conn *websocket.Conn, body []byte) error {
		mu.Lock()
		defer mu.Unlock()
		return writeRealtimeMessage(c, conn, body)
	}

	readerResults := make(chan realtimeReaderResult, 2)
	clientWriteFailed := make(chan error, 1)
	pingStop := make(chan struct{})
	var readers sync.WaitGroup
	readers.Add(3)
	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() {
			close(pingStop)
			_ = clientConn.Close()
			_ = targetConn.Close()
			readers.Wait()
		})
	}
	defer stop()

	pingInterval := realtimeWSPingInterval
	if half := readIdleTimeout / 2; half > 0 && half < pingInterval {
		pingInterval = half
	}
	common.RelayGo(func() {
		defer readers.Done()
		ticker := time.NewTicker(pingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-pingStop:
				return
			case <-requestDone:
				return
			case <-ticker.C:
				deadline := time.Now().Add(realtimeWSWriteTimeout)
				if err := clientConn.WriteControl(websocket.PingMessage, nil, deadline); err != nil {
					return
				}
				if err := targetConn.WriteControl(websocket.PingMessage, nil, deadline); err != nil {
					return
				}
			}
		}
	})

	usage := &dto.RealtimeUsage{}
	localUsage := &dto.RealtimeUsage{}
	sumUsage := &dto.RealtimeUsage{}
	var usageMu sync.Mutex

	common.RelayGo(func() {
		var readerErr error
		var closeCode int
		var clientErr *types.OpenAIError
		defer readers.Done()
		defer func() {
			if recovered := recover(); recovered != nil {
				readerErr = fmt.Errorf("panic in client reader: %v", recovered)
				closeCode = websocket.CloseInternalServerErr
			}
			readerResults <- realtimeReaderResult{fromClient: true, err: readerErr, closeCode: closeCode, clientErr: clientErr}
		}()
		lastAccessCheck := time.Now()
		for {
			select {
			case <-requestDone:
				return
			default:
				refreshReadDeadline(clientConn)
				_, message, err := clientConn.ReadMessage()
				if err != nil {
					if !websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
						readerErr = fmt.Errorf("error reading from client: %v", err)
					}
					return
				}

				realtimeEvent := &dto.RealtimeEvent{}
				if err := common.Unmarshal(message, realtimeEvent); err != nil {
					readerErr = fmt.Errorf("error unmarshalling message: %v", err)
					closeCode = websocket.CloseInvalidFramePayloadData
					clientErr = &types.OpenAIError{
						Message: "Invalid JSON payload",
						Type:    "invalid_request_error",
						Code:    "invalid_json",
					}
					return
				}

				// GAP-P1-19 #3: Re-validate user, API key, team, site, group, and
				// balance before forwarding new client turns (or periodically on audio).
				mustCheck := realtimeEvent.Type == "response.create" ||
					realtimeEvent.Type == "input_audio_buffer.commit" ||
					realtimeEvent.Type == "conversation.item.create" ||
					realtimeEvent.Type == dto.RealtimeEventTypeSessionUpdate ||
					time.Since(lastAccessCheck) >= 2*time.Second
				if mustCheck {
					if accessErr := service.RevalidateRealtimeTurnAccess(c, info); accessErr != nil {
						readerErr = accessErr
						closeCode = websocket.ClosePolicyViolation
						clientErr = &types.OpenAIError{
							Message: accessErr.Error(),
							Type:    "invalid_request_error",
							Code:    "access_denied",
						}
						return
					}
					lastAccessCheck = time.Now()
				}

				usageMu.Lock()
				if realtimeEvent.Type == dto.RealtimeEventTypeSessionUpdate && realtimeEvent.Session != nil && realtimeEvent.Session.Tools != nil {
					info.RealtimeTools = realtimeEvent.Session.Tools
				}
				textToken, audioToken, err := service.CountTokenRealtime(info, *realtimeEvent, info.UpstreamModelName)
				if err == nil {
					localUsage.TotalTokens += textToken + audioToken
					localUsage.InputTokens += textToken + audioToken
					localUsage.InputTokenDetails.TextTokens += textToken
					localUsage.InputTokenDetails.AudioTokens += audioToken
				}
				usageMu.Unlock()
				if err != nil {
					readerErr = fmt.Errorf("error counting text token: %v", err)
					return
				}
				logger.LogInfo(c, common.LogText("type: %s, textToken: %d, audioToken: %d", realtimeEvent.Type, textToken, audioToken))

				if err := writeLocked(&targetWriteMu, targetConn, message); err != nil {
					readerErr = fmt.Errorf("error writing to target: %v", err)
					return
				}
			}
		}
	})

	common.RelayGo(func() {
		var readerErr error
		var closeCode int
		var clientErr *types.OpenAIError
		clientWritable := true
		defer readers.Done()
		defer func() {
			if recovered := recover(); recovered != nil {
				readerErr = fmt.Errorf("panic in target reader: %v", recovered)
				closeCode = websocket.CloseInternalServerErr
			}
			readerResults <- realtimeReaderResult{err: readerErr, closeCode: closeCode, clientErr: clientErr}
		}()
		for {
			select {
			case <-requestDone:
				return
			default:
				refreshReadDeadline(targetConn)
				_, message, err := targetConn.ReadMessage()
				if err != nil {
					if !websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
						readerErr = fmt.Errorf("error reading from target: %v", err)
					}
					return
				}
				info.SetFirstResponseTime()
				realtimeEvent := &dto.RealtimeEvent{}
				if err := common.Unmarshal(message, realtimeEvent); err != nil {
					readerErr = fmt.Errorf("error unmarshalling message: %v", err)
					closeCode = websocket.CloseInternalServerErr
					clientErr = &types.OpenAIError{
						Message: "Upstream returned invalid JSON",
						Type:    "server_error",
						Code:    "upstream_error",
					}
					return
				}

				var pendingCharge *dto.RealtimeUsage
				usageMu.Lock()
				if realtimeEvent.Type == dto.RealtimeEventTypeResponseDone {
					var realtimeUsage *dto.RealtimeUsage
					if realtimeEvent.Response != nil {
						realtimeUsage = realtimeEvent.Response.Usage
					}
					if realtimeUsage != nil {
						accumulateRealtimeUsage(usage, realtimeUsage)
						pendingCharge = usage
						usage = &dto.RealtimeUsage{}
						localUsage = &dto.RealtimeUsage{}
					} else {
						textToken, audioToken, err := service.CountTokenRealtime(info, *realtimeEvent, info.UpstreamModelName)
						if err != nil {
							usageMu.Unlock()
							readerErr = fmt.Errorf("error counting text token: %v", err)
							return
						}
						logger.LogInfo(c, common.LogText("type: %s, textToken: %d, audioToken: %d", realtimeEvent.Type, textToken, audioToken))
						localUsage.TotalTokens += textToken + audioToken
						info.IsFirstRequest = false
						localUsage.InputTokens += textToken + audioToken
						localUsage.InputTokenDetails.TextTokens += textToken
						localUsage.InputTokenDetails.AudioTokens += audioToken
						pendingCharge = localUsage
						localUsage = &dto.RealtimeUsage{}
					}
					accumulateRealtimeUsage(sumUsage, pendingCharge)
					logger.LogInfo(c, common.LogText("realtime streaming sumUsage: %v", sumUsage))
					logger.LogInfo(c, common.LogText("realtime streaming localUsage: %v", localUsage))
				} else if realtimeEvent.Type == dto.RealtimeEventTypeSessionUpdated || realtimeEvent.Type == dto.RealtimeEventTypeSessionCreated {
					if realtimeEvent.Session != nil {
						info.InputAudioFormat = common.GetStringIfEmpty(realtimeEvent.Session.InputAudioFormat, info.InputAudioFormat)
						info.OutputAudioFormat = common.GetStringIfEmpty(realtimeEvent.Session.OutputAudioFormat, info.OutputAudioFormat)
					}
				} else {
					textToken, audioToken, err := service.CountTokenRealtime(info, *realtimeEvent, info.UpstreamModelName)
					if err != nil {
						usageMu.Unlock()
						readerErr = fmt.Errorf("error counting text token: %v", err)
						return
					}
					logger.LogInfo(c, common.LogText("type: %s, textToken: %d, audioToken: %d", realtimeEvent.Type, textToken, audioToken))
					localUsage.TotalTokens += textToken + audioToken
					localUsage.OutputTokens += textToken + audioToken
					localUsage.OutputTokenDetails.TextTokens += textToken
					localUsage.OutputTokenDetails.AudioTokens += audioToken
				}
				usageMu.Unlock()

				if pendingCharge != nil {
					if err := service.PreWssConsumeQuota(c, info, pendingCharge); err != nil {
						readerErr = fmt.Errorf("error consume usage: %v", err)
						closeCode = websocket.ClosePolicyViolation
						clientErr = &types.OpenAIError{
							Message: err.Error(),
							Type:    "insufficient_quota",
							Code:    "quota_exceeded",
						}
						return
					}
				}

				if clientWritable {
					if err := writeLocked(&clientWriteMu, clientConn, message); err != nil {
						clientWritable = false
						clientWriteFailed <- fmt.Errorf("error writing to client: %v", err)
					}
				}
			}
		}
	})

	var firstResult *realtimeReaderResult
	select {
	case result := <-readerResults:
		firstResult = &result
	case err := <-clientWriteFailed:
		firstResult = &realtimeReaderResult{fromClient: true, err: err}
	case <-requestDone:
	}
	if firstResult == nil {
		writeRealtimeClose(clientConn)
		writeRealtimeClose(targetConn)
	} else {
		if firstResult.err != nil {
			logger.LogError(c, common.LogText("realtime error: %s", firstResult.err.Error()))
		}
		if firstResult.clientErr != nil || firstResult.closeCode != 0 {
			clientWriteMu.Lock()
			if firstResult.clientErr != nil {
				_ = clientConn.SetWriteDeadline(time.Now().Add(time.Second))
				helper.WssError(c, clientConn, *firstResult.clientErr)
			}
			code := firstResult.closeCode
			if code == 0 {
				code = websocket.ClosePolicyViolation
			}
			reason := ""
			if firstResult.clientErr != nil {
				reason = firstResult.clientErr.Message
				if len(reason) > 120 {
					reason = reason[:120]
				}
			}
			writeRealtimeCloseCode(clientConn, code, reason)
			clientWriteMu.Unlock()
		}
		if firstResult.fromClient {
			writeRealtimeClose(targetConn)
		} else if firstResult.clientErr == nil && firstResult.closeCode == 0 {
			writeRealtimeClose(clientConn)
		}
		timer := time.NewTimer(realtimeWSCloseDrainTimeout)
	drain:
		for {
			select {
			case result := <-readerResults:
				if result.err != nil {
					logger.LogError(c, common.LogText("realtime error: %s", result.err.Error()))
				}
				if result.fromClient != firstResult.fromClient {
					break drain
				}
			case <-timer.C:
				break drain
			case <-requestDone:
				break drain
			}
		}
		timer.Stop()
	}
	stop()

	if usage.TotalTokens != 0 || usage.InputTokens != 0 || usage.OutputTokens != 0 {
		if err := preConsumeUsage(c, info, usage, sumUsage); err != nil {
			logger.LogError(c, common.LogText("realtime disconnect preConsumeUsage failed: %s", err.Error()))
		}
	}
	if localUsage.TotalTokens != 0 || localUsage.InputTokens != 0 || localUsage.OutputTokens != 0 {
		if err := preConsumeUsage(c, info, localUsage, sumUsage); err != nil {
			logger.LogError(c, common.LogText("realtime disconnect localUsage preConsumeUsage failed: %s", err.Error()))
		}
	}

	return nil, sumUsage
}

func writeRealtimeMessage(c *gin.Context, conn *websocket.Conn, body []byte) error {
	if err := conn.SetWriteDeadline(time.Now().Add(realtimeWSWriteTimeout)); err != nil {
		return err
	}
	return helper.WssString(c, conn, string(body))
}

func writeRealtimeClose(conn *websocket.Conn) {
	writeRealtimeCloseCode(conn, websocket.CloseNormalClosure, "")
}

func writeRealtimeCloseCode(conn *websocket.Conn, code int, text string) {
	_ = conn.WriteControl(
		websocket.CloseMessage,
		websocket.FormatCloseMessage(code, text),
		time.Now().Add(time.Second),
	)
}

func addOptIntPtr(dst **int, src *int) {
	if src == nil {
		return
	}
	val := max(*src, 0)
	if *dst == nil {
		*dst = &val
		return
	}
	**dst += val
}

func accumulateRealtimeUsage(dst, src *dto.RealtimeUsage) {
	if dst == nil || src == nil {
		return
	}
	inTokens := max(src.InputTokens, 0)
	outTokens := max(src.OutputTokens, 0)
	inText := max(src.InputTokenDetails.TextTokens, 0)
	inAudio := max(src.InputTokenDetails.AudioTokens, 0)
	inImage := max(src.InputTokenDetails.ImageTokens, 0)
	outText := max(src.OutputTokenDetails.TextTokens, 0)
	outAudio := max(src.OutputTokenDetails.AudioTokens, 0)
	outImage := max(src.OutputTokenDetails.ImageTokens, 0)
	outReasoning := max(src.OutputTokenDetails.ReasoningTokens, 0)
	srcTotal := src.TotalTokens
	if srcTotal <= 0 {
		srcTotal = max(
			inTokens+outTokens,
			inText+inAudio+inImage+outText+outAudio+outImage,
		)
	}
	dst.TotalTokens += max(srcTotal, 0)
	dst.InputTokens += inTokens
	dst.OutputTokens += outTokens
	dst.InputTokenDetails.CachedTokens += max(src.InputTokenDetails.CachedTokens, 0)
	dst.InputTokenDetails.CachedCreationTokens += max(src.InputTokenDetails.CachedCreationTokens, 0)
	dst.InputTokenDetails.CacheWriteTokens += max(src.InputTokenDetails.CacheWriteTokens, 0)
	dst.InputTokenDetails.CacheCreationInputTokens += max(src.InputTokenDetails.CacheCreationInputTokens, 0)
	dst.InputTokenDetails.TextTokens += inText
	dst.InputTokenDetails.AudioTokens += inAudio
	dst.InputTokenDetails.ImageTokens += inImage
	if src.InputTokenDetails.CachedTokensDetails != nil {
		if dst.InputTokenDetails.CachedTokensDetails == nil {
			dst.InputTokenDetails.CachedTokensDetails = &dto.CachedTokenDetails{}
		}
		addOptIntPtr(&dst.InputTokenDetails.CachedTokensDetails.TextTokens, src.InputTokenDetails.CachedTokensDetails.TextTokens)
		addOptIntPtr(&dst.InputTokenDetails.CachedTokensDetails.ImageTokens, src.InputTokenDetails.CachedTokensDetails.ImageTokens)
		addOptIntPtr(&dst.InputTokenDetails.CachedTokensDetails.AudioTokens, src.InputTokenDetails.CachedTokensDetails.AudioTokens)
	}
	if src.InputTokenDetails.CacheWriteTokensDetails != nil {
		if dst.InputTokenDetails.CacheWriteTokensDetails == nil {
			dst.InputTokenDetails.CacheWriteTokensDetails = &dto.CacheWriteTokenDetails{}
		}
		dst.InputTokenDetails.CacheWriteTokensDetails.TTL30mTokens += max(src.InputTokenDetails.CacheWriteTokensDetails.TTL30mTokens, 0)
		dst.InputTokenDetails.CacheWriteTokensDetails.TTL12hTokens += max(src.InputTokenDetails.CacheWriteTokensDetails.TTL12hTokens, 0)
	}
	dst.OutputTokenDetails.TextTokens += outText
	dst.OutputTokenDetails.AudioTokens += outAudio
	dst.OutputTokenDetails.ImageTokens += outImage
	dst.OutputTokenDetails.ReasoningTokens += outReasoning
}

func preConsumeUsage(ctx *gin.Context, info *relaycommon.RelayInfo, usage *dto.RealtimeUsage, totalUsage *dto.RealtimeUsage) error {
	if usage == nil || totalUsage == nil {
		return fmt.Errorf("invalid usage pointer")
	}

	accumulateRealtimeUsage(totalUsage, usage)
	return service.PreWssConsumeQuota(ctx, info, usage)
}
