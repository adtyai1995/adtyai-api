package openai

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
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
	"github.com/tidwall/gjson"
	"golang.org/x/sync/semaphore"
)

// ObserveResponsesWSOutput applies the same generated-content test to native
// WebSocket frames as to Responses SSE, after the caller has matched the turn.
func ObserveResponsesWSOutput(info *relaycommon.RelayInfo, event *dto.ResponsesStreamResponse, at time.Time) {
	observeResponsesOutput(info, event, at)
}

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
	fromClient      bool
	upstreamFailure bool
	err             error
	closeCode       int
	clientErr       *types.OpenAIError
}

type realtimeFrame struct {
	body []byte
	at   time.Time
}

type realtimeInput struct {
	frames    chan realtimeFrame
	budget    *semaphore.Weighted
	stop      context.CancelFunc
	connected atomic.Bool
	err       error // published by closing frames
}

func realtimeReadLimit() int64 {
	maxMB := constant.MaxRequestBodyMB
	if maxMB <= 0 {
		maxMB = 128
	}
	return int64(maxMB) << 20
}

// StartRealtimeInput owns all reads, including during a dial retry. Keep
// early session and create frames in order while still reading peer closes.
// Bound the backlog by both frame count and one request's byte budget.
func StartRealtimeInput(c *gin.Context, conn *websocket.Conn) *realtimeInput {
	const key = "realtime_client_input"
	if existing, ok := c.Get(key); ok {
		return existing.(*realtimeInput)
	}
	ctx, cancel := context.WithCancel(c.Request.Context())
	c.Request = c.Request.WithContext(ctx)
	readCtx, stop := context.WithCancel(ctx)
	limit := realtimeReadLimit()
	input := &realtimeInput{frames: make(chan realtimeFrame, 16), budget: semaphore.NewWeighted(limit), stop: stop}
	c.Set(key, input)
	conn.SetReadLimit(limit)
	idle := realtimeWSReadIdleTimeout()
	conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(idle)) })
	common.RelayGo(func() {
		defer close(input.frames)
		for {
			_ = conn.SetReadDeadline(time.Now().Add(idle))
			_, body, err := conn.ReadMessage()
			if err != nil {
				input.err = err
				// Once connected, let the handler drain final upstream usage.
				if !input.connected.Load() {
					cancel()
				}
				return
			}
			frame := realtimeFrame{body: body, at: time.Now()}
			if input.budget.Acquire(readCtx, int64(len(body))) != nil {
				return
			}
			select {
			case input.frames <- frame:
			case <-readCtx.Done():
				return
			}
		}
	})
	return input
}

// Only committed input can belong to a generation. The two socket readers
// share the input queue, while only the upstream reader owns response IDs.
type realtimeInputUsage struct {
	bufferedAudio  int
	awaitingCommit int
	committed      dto.RealtimeUsage
}

func (in *realtimeInputUsage) observe(kind string, text, audio int) {
	switch kind {
	case "input_audio_buffer.append":
		in.bufferedAudio += audio
		return
	case "input_audio_buffer.clear":
		in.bufferedAudio = 0
		return
	case "input_audio_buffer.commit":
		in.awaitingCommit++
		audio = in.bufferedAudio
		in.bufferedAudio = 0
	case "input_audio_buffer.committed":
		// A delayed acknowledgement must not consume the next buffer. VAD
		// can also commit without a client commit event.
		if in.awaitingCommit > 0 {
			in.awaitingCommit--
			return
		}
		audio = in.bufferedAudio
		in.bufferedAudio = 0
	}
	in.committed.InputTokens += text + audio
	in.committed.TotalTokens += text + audio
	in.committed.InputTokenDetails.TextTokens += text
	in.committed.InputTokenDetails.AudioTokens += audio
}

type realtimeGeneration struct {
	usage    dto.RealtimeUsage
	deltaIDs map[string]bool
}

type realtimeUsageLedger struct {
	active map[string]*realtimeGeneration
	// A nil value means the authoritative usage was already counted. Keep
	// estimated terminals until drain so a measured alias can replace them.
	completed map[string]*dto.RealtimeUsage
	sum       dto.RealtimeUsage
}

func (l *realtimeUsageLedger) observe(c *gin.Context, info *relaycommon.RelayInfo, input *realtimeInputUsage, event *dto.RealtimeEvent, body []byte, id string) (*dto.RealtimeUsage, bool, error) {
	kind := event.Type
	switch kind {
	case dto.RealtimeEventTypeSessionUpdated, dto.RealtimeEventTypeSessionCreated:
		if event.Session != nil {
			info.InputAudioFormat = common.GetStringIfEmpty(event.Session.InputAudioFormat, info.InputAudioFormat)
			info.OutputAudioFormat = common.GetStringIfEmpty(event.Session.OutputAudioFormat, info.OutputAudioFormat)
		}
		return nil, false, nil
	case "input_audio_buffer.committed", dto.RealtimeEventConversationItemCreated, "conversation.item.added":
		text, audio, err := service.CountTokenRealtime(info, *event, info.UpstreamModelName)
		if err == nil {
			input.observe(kind, text, audio)
		}
		return nil, false, err
	}
	if !strings.HasPrefix(kind, "response.") {
		return nil, false, nil
	}
	terminal := false
	switch kind {
	case dto.RealtimeEventTypeResponseDone, "response.failed", "response.cancelled", "response.canceled", "response.incomplete":
		terminal = true
	}
	if !terminal && kind != "response.created" && !strings.HasSuffix(kind, ".delta") {
		return nil, false, nil
	}
	if id == "" && len(l.active) == 1 && kind != "response.created" {
		for sole := range l.active {
			id = sole
		}
	}
	old, finished := l.completed[id]
	if finished && (!terminal || old == nil) {
		return nil, false, nil
	}
	turn := l.active[id]
	if !finished && turn == nil {
		// A compatible server can omit the ID until the first delta or done.
		if id != "" && kind != "response.created" && len(l.active) == 1 && l.active[""] != nil {
			turn = l.active[""]
			delete(l.active, "")
		} else {
			turn = &realtimeGeneration{}
			conv := gjson.GetBytes(body, "response.conversation_id")
			if !conv.Exists() || conv.Type != gjson.Null {
				turn.usage = input.committed
				input.committed = dto.RealtimeUsage{}
			}
		}
		l.active[id] = turn
	}
	if terminal && event.Response != nil && event.Response.Usage != nil {
		measured := &dto.RealtimeUsage{}
		accumulateRealtimeUsage(measured, event.Response.Usage)
		if measured.TotalTokens == 0 && !finished && gjson.GetBytes(body, "response.usage.total_tokens").Type == gjson.Number {
			// Explicit zero (e.g. cancelled before inference) supersedes
			// deltas. A later nonzero measurement may still arrive.
			delete(l.active, id)
			if id != "" {
				l.completed[id] = measured
			}
			return nil, false, nil
		}
		if measured.TotalTokens > 0 {
			delete(l.active, id)
			if id != "" {
				l.completed[id] = nil
			}
			accumulateRealtimeUsage(&l.sum, measured)
			if old != nil && old.TotalTokens > 0 {
				// The provisional charge is already in RealtimeAlreadyCharged.
				// SettleBilling reconciles it with this measurement exactly once.
				service.FinalizeRealtimeEstimate(c, info, measured)
				return nil, false, nil
			}
			return measured, false, nil
		}
	}
	if finished || kind == "response.created" {
		return nil, false, nil
	}
	if !terminal && event.EventId != "" {
		if turn.deltaIDs[event.EventId] {
			return nil, false, nil
		}
		if turn.deltaIDs == nil {
			turn.deltaIDs = make(map[string]bool)
		}
		turn.deltaIDs[event.EventId] = true
	}
	usage := &turn.usage
	text, audio, err := service.CountTokenRealtime(info, *event, info.UpstreamModelName)
	if err != nil {
		return nil, false, err
	}
	usage.TotalTokens += text + audio
	if !terminal {
		usage.OutputTokens += text + audio
		usage.OutputTokenDetails.TextTokens += text
		usage.OutputTokenDetails.AudioTokens += audio
		return nil, false, nil
	}
	info.IsFirstRequest = false
	usage.InputTokens += text + audio
	usage.InputTokenDetails.TextTokens += text
	usage.InputTokenDetails.AudioTokens += audio
	delete(l.active, id)
	if id != "" {
		turn.deltaIDs = nil
		l.completed[id] = usage
	} else {
		accumulateRealtimeUsage(&l.sum, usage)
	}
	if usage.TotalTokens == 0 {
		return nil, false, nil
	}
	return usage, id != "", nil
}

func OpenaiRealtimeHandler(c *gin.Context, info *relaycommon.RelayInfo) (*types.NewAPIError, *dto.RealtimeUsage) {
	if info == nil || info.ClientWs == nil || info.TargetWs == nil {
		return types.NewError(fmt.Errorf("invalid websocket connection"), types.ErrorCodeBadResponse), nil
	}

	traffic := service.StartRealtimeTraffic(c, info)
	info.IsStream = true
	clientConn := info.ClientWs
	targetConn := info.TargetWs
	input := StartRealtimeInput(c, clientConn)
	input.connected.Store(true)
	targetConn.SetReadLimit(realtimeReadLimit())

	readIdleTimeout := realtimeWSReadIdleTimeout()
	refreshReadDeadline := func(conn *websocket.Conn) {
		_ = conn.SetReadDeadline(time.Now().Add(readIdleTimeout))
	}
	refreshReadDeadline(targetConn)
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
			input.stop()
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

	var inputUsage realtimeInputUsage
	ledger := realtimeUsageLedger{active: make(map[string]*realtimeGeneration), completed: make(map[string]*dto.RealtimeUsage)}
	var usageMu sync.Mutex

	common.RelayGo(func() {
		var readerErr error
		var closeCode int
		var clientErr *types.OpenAIError
		var upstreamFailure bool
		defer readers.Done()
		defer func() {
			if recovered := recover(); recovered != nil {
				readerErr = fmt.Errorf("panic in client reader: %v", recovered)
				closeCode = websocket.CloseInternalServerErr
			}
			readerResults <- realtimeReaderResult{fromClient: true, upstreamFailure: upstreamFailure, err: readerErr, closeCode: closeCode, clientErr: clientErr}
		}()
		lastAccessCheck := time.Now()
		for {
			select {
			case <-requestDone:
				return
			case frame, ok := <-input.frames:
				if !ok {
					if err := input.err; err != nil && !websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
						readerErr = fmt.Errorf("error reading from client: %v", err)
					}
					return
				}
				message, received := frame.body, frame.at
				input.budget.Release(int64(len(message)))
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
					inputUsage.observe(realtimeEvent.Type, textToken, audioToken)
				}
				usageMu.Unlock()
				if err != nil {
					readerErr = fmt.Errorf("error counting text token: %v", err)
					return
				}
				logger.LogInfo(c, common.LogText("type: %s, textToken: %d, audioToken: %d", realtimeEvent.Type, textToken, audioToken))

				// Register before the write so a fast response can bind its create.
				traffic.ClientEvent(realtimeEvent.Type, realtimeEvent.EventId, message, received)
				if err := writeLocked(&targetWriteMu, targetConn, message); err != nil {
					upstreamFailure = true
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
		upstreamFailure := false
		clientWritable := true
		forward := func(message []byte) {
			if clientWritable {
				if err := writeLocked(&clientWriteMu, clientConn, message); err != nil {
					clientWritable = false
					clientWriteFailed <- fmt.Errorf("error writing to client: %v", err)
				}
			}
		}
		defer readers.Done()
		defer func() {
			if recovered := recover(); recovered != nil {
				readerErr = fmt.Errorf("panic in target reader: %v", recovered)
				closeCode = websocket.CloseInternalServerErr
			}
			readerResults <- realtimeReaderResult{upstreamFailure: upstreamFailure, err: readerErr, closeCode: closeCode, clientErr: clientErr}
		}()
		for {
			select {
			case <-requestDone:
				return
			default:
				refreshReadDeadline(targetConn)
				_, message, err := targetConn.ReadMessage()
				received := time.Now()
				if err != nil {
					upstreamFailure = true
					if !websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
						readerErr = fmt.Errorf("error reading from target: %v", err)
					}
					return
				}
				info.SetFirstResponseTime()
				realtimeEvent := &dto.RealtimeEvent{}
				if err := common.Unmarshal(message, realtimeEvent); err != nil {
					readerErr = fmt.Errorf("error unmarshalling message: %v", err)
					upstreamFailure = true
					closeCode = websocket.CloseInternalServerErr
					clientErr = &types.OpenAIError{
						Message: "Upstream returned invalid JSON",
						Type:    "server_error",
						Code:    "upstream_error",
					}
					return
				}

				if realtimeEvent.Type == "response.completed" {
					// Normalize only for accounting. The client receives the original frame.
					realtimeEvent.Type = dto.RealtimeEventTypeResponseDone
				}
				id := service.RealtimeResponseID(message)
				if _, replay := ledger.completed[id]; !replay && c.Request.Context().Err() == nil {
					traffic.UpstreamEvent(realtimeEvent, message, received)
				}
				usageMu.Lock()
				pendingCharge, provisional, countErr := ledger.observe(c, info, &inputUsage, realtimeEvent, message, id)
				usageMu.Unlock()
				if countErr != nil {
					upstreamFailure = true
					readerErr = fmt.Errorf("error counting realtime token: %w", countErr)
					return
				}
				if pendingCharge != nil {
					charge := service.PreWssConsumeQuota
					if provisional {
						charge = service.PreWssEstimatedQuota
					}
					if err := charge(c, info, pendingCharge); err != nil {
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

				forward(message)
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
	traffic.End(firstResult != nil && firstResult.upstreamFailure && c.Request.Context().Err() == nil)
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

	for _, usage := range ledger.completed {
		if usage != nil && usage.TotalTokens > 0 {
			accumulateRealtimeUsage(&ledger.sum, usage)
			service.FinalizeRealtimeEstimate(c, info, usage)
		}
	}
	for _, turn := range ledger.active {
		usage := &turn.usage
		if usage.TotalTokens == 0 {
			continue
		}
		if err := preConsumeUsage(c, info, usage, &ledger.sum); err != nil {
			logger.LogError(c, common.LogText("realtime disconnect localUsage preConsumeUsage failed: %s", err.Error()))
		}
	}
	return nil, &ledger.sum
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
