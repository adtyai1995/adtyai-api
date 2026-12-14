package service

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// Each generation has its own terminal event. A connection-level once would
// lose subsequent turns, including failures after a successful first turn.
func (series trafficSeries) recordWSTurn(start, first, at time.Time, success bool) {
	if !series.enabled() {
		return
	}
	sample := trafficSample{trafficSeries: series, at: at, success: success}
	if success && !start.IsZero() && first.After(start) && !first.After(at) {
		sample.kind = "ttft"
		sample.ms = float64(first.Sub(start)) / float64(time.Millisecond)
	}
	sample.record()
}

// WebSocketHandshakeError keeps only the failure class from a rejected
// upgrade. Neither a provider's message nor its credentials may be relayed.
func WebSocketHandshakeError(status int, body []byte) *types.NewAPIError {
	failure := gjson.GetBytes(body, "error")
	if !failure.IsObject() {
		failure = gjson.ParseBytes(body)
	}
	code, typ := failure.Get("code").String(), failure.Get("type").String()
	message := failure.Get("message").String()
	if message == "" {
		message = failure.Get("error").String()
	}
	if message == "" && !failure.IsObject() {
		message = string(body)
	}
	const publicMessage = "upstream error: websocket dial failed"
	if relaycommon.UpstreamBalanceInsufficient(code, message) || relaycommon.UpstreamBalanceInsufficient("", typ) {
		// Retry uses the internal error code. ToOpenAIError must retain the
		// same public dial error as other rejected handshakes.
		err := types.WithOpenAIError(types.OpenAIError{Type: "upstream_error", Code: "insufficient_balance", Message: publicMessage}, status)
		err.RelayError = types.OpenAIError{Type: string(types.ErrorTypeNewAPIError), Code: types.ErrorCodeDoRequestFailed, Message: publicMessage}
		return err
	}
	err := types.NewErrorWithStatusCode(errors.New(publicMessage), types.ErrorCodeDoRequestFailed, status)
	// Keep the generic public dial error while preserving the original
	// classification when the HTTP status alone would give the wrong result.
	if count := trafficFailure(status, code, typ); count != trafficFailure(status, "", "") {
		kind := "invalid_request_error"
		if count {
			kind = "server_error"
		}
		err.RelayError = types.OpenAIError{Type: kind, Message: publicMessage}
	}
	return err
}

// RecordResponsesWSTraffic runs after selection and dial retries. A rejected
// selection has no RelayInfo yet, and a locked connection can fail before it
// has restored the channel context for this turn.
func RecordResponsesWSTraffic(c *gin.Context, info *relaycommon.RelayInfo, apiErr *types.NewAPIError, at time.Time) {
	if errors.Is(c.Request.Context().Err(), context.Canceled) {
		return
	}
	if info == nil {
		if apiErr != nil && (apiErr.StatusCode == http.StatusServiceUnavailable || types.IsChannelError(apiErr)) {
			series := requestTrafficSeries(c, common.GetContextKeyString(c, constant.ContextKeyUsingGroup), common.GetContextKeyString(c, constant.ContextKeyOriginalModel))
			series.recordRouteMiss(at)
		}
		return
	}
	success, count := relayTrafficOutcome(info, apiErr)
	if count {
		requestTrafficSeries(c, info.UsingGroup, info.OriginModelName).recordWSTurn(info.StartTime, info.TrafficFirstOutputTime, at, success)
	}
}

const realtimeTrafficKey = "adty_realtime_traffic"

type realtimeTurn struct {
	start, first                  time.Time
	eventID, responseID           string
	cancelling, detached, refused bool
	cancelID                      string
}

// RealtimeTraffic is shared by the two socket readers and the channel close
// hook. Keep only correlation IDs and times, never a Gin context or payload.
type RealtimeTraffic struct {
	mu              sync.Mutex
	series          trafficSeries
	started, closed bool
	turns           []realtimeTurn
	recent          []string
}

// RealtimeTrafficFor allows the channel manager to stop observation before
// closing either socket. Preparing that hook does not claim the HTTP outcome.
func RealtimeTrafficFor(c *gin.Context) *RealtimeTraffic {
	if v, ok := c.Get(realtimeTrafficKey); ok {
		return v.(*RealtimeTraffic)
	}
	t := &RealtimeTraffic{}
	c.Set(realtimeTrafficKey, t)
	return t
}

func StartRealtimeTraffic(c *gin.Context, info *relaycommon.RelayInfo) *RealtimeTraffic {
	t := RealtimeTrafficFor(c)
	t.mu.Lock()
	defer t.mu.Unlock()
	t.started = true
	if !info.IsPlayground && !info.PerformanceBusinessRejection && !info.IsChannelTest {
		t.series = requestTrafficSeries(c, info.UsingGroup, info.OriginModelName)
	}
	return t
}

// RealtimeTrafficStarted excludes even an idle established session from the
// ordinary final-attempt recorder. Dial failures still belong to that recorder.
func RealtimeTrafficStarted(c *gin.Context) bool {
	v, ok := c.Get(realtimeTrafficKey)
	if !ok {
		return false
	}
	t := v.(*RealtimeTraffic)
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.started
}

// Bound unacknowledged client creates as well as upstream-generated turns.
// Exceeding this limit never blocks forwarding or changes accounting.
const maxRealtimeTrafficTurns = 64

func (t *RealtimeTraffic) ClientEvent(kind, eventID string, body []byte, at time.Time) {
	if kind != "response.create" && kind != "response.cancel" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return
	}
	if kind == "response.create" {
		if len(t.turns) < maxRealtimeTrafficTurns && t.series.enabled() {
			t.turns = append(t.turns, realtimeTurn{start: at, eventID: eventID, detached: gjson.GetBytes(body, "response.conversation").String() == "none"})
		}
		return
	}
	id := gjson.GetBytes(body, "response_id").String()
	for i := range t.turns {
		turn := &t.turns[i]
		if id == "" && !turn.detached || id != "" && id == turn.responseID {
			turn.cancelling, turn.cancelID = true, eventID
			return
		}
	}
}

// Bind unacknowledged creates in send order, then correlate by response ID.
// An error referencing another client event (e.g. session.update) must not
// terminate a generation. A rejected cancel leaves the response active.
func (t *RealtimeTraffic) matchTurn(id, eventID string, conversation gjson.Result) int {
	unbound := -1
	for i := range t.turns {
		turn := &t.turns[i]
		if eventID != "" && turn.cancelID == eventID {
			turn.cancelling, turn.cancelID = false, ""
			return -1
		}
		if id != "" && turn.responseID == id || eventID != "" && turn.eventID == eventID {
			return i
		}
		if unbound < 0 && turn.responseID == "" && (!conversation.Exists() || turn.detached == (conversation.Type == gjson.Null)) {
			unbound = i
		}
	}
	if eventID != "" {
		return -1
	}
	if id == "" && len(t.turns) == 1 {
		return 0
	}
	return unbound
}

// Some compatible servers send the first usable output only on a done
// event. Item IDs, status changes and empty content are not output.
func realtimeItemHasOutput(item gjson.Result) bool {
	if item.Get("arguments").String() != "" || item.Get("name").String() != "" {
		return true
	}
	for _, part := range item.Get("content").Array() {
		if part.Get("text").String() != "" || part.Get("transcript").String() != "" || part.Get("audio").String() != "" {
			return true
		}
	}
	return false
}

// RealtimeResponseID identifies a generation, not the individual frame's
// event_id. Some providers use response_id even on terminal frames.
func RealtimeResponseID(body []byte) string {
	if id := gjson.GetBytes(body, "response.id").String(); id != "" {
		return id
	}
	return gjson.GetBytes(body, "response_id").String()
}

func (t *RealtimeTraffic) UpstreamEvent(event *dto.RealtimeEvent, body []byte, at time.Time) {
	kind := event.Type
	created := kind == "response.created"
	refusal := kind == "response.refusal.delta" || kind == "response.refusal.done" || gjson.GetBytes(body, "part.type").String() == "refusal"
	var output bool
	switch kind {
	case "response.refusal.delta", "response.refusal.done":
	case "response.content_part.added", "response.content_part.done":
		if !refusal {
			return
		}
	case "response.created", "response.done", "response.completed", "response.failed", "response.error", "response.incomplete", "response.cancelled", "response.canceled", "error":
	case "response.output_text.done", "response.text.done", "response.audio_transcript.done", "response.output_audio_transcript.done", "response.function_call_arguments.done":
		output = gjson.GetBytes(body, "text").String() != "" || gjson.GetBytes(body, "transcript").String() != "" || gjson.GetBytes(body, "arguments").String() != ""
		if !output {
			return
		}
	case "response.output_item.added", "response.output_item.done":
		item := gjson.GetBytes(body, "item")
		refusal = item.Get(`content.#(type=="refusal")`).Exists()
		if !refusal && !realtimeItemHasOutput(item) {
			return
		}
		output = true
	default:
		if event.Delta == "" || !strings.HasPrefix(kind, "response.") || !strings.HasSuffix(kind, ".delta") {
			return
		}
		output = true
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || len(t.turns) == 0 && !created {
		return
	}
	if !refusal && output && len(t.turns) == 1 && !t.turns[0].first.IsZero() {
		return
	}
	id := RealtimeResponseID(body)
	if id != "" && slices.Contains(t.recent, id) {
		return
	}
	var eventID string
	if kind == "error" || kind == "response.error" {
		eventID = gjson.GetBytes(body, "error.event_id").String()
		if eventID == "" {
			switch gjson.GetBytes(body, "error.code").String() {
			case "response_not_found", "response_not_active", "response_already_completed", "response_cancel_not_active":
				// An unaddressed rejection can only resolve one pending cancel.
				var pending *realtimeTurn
				for i := range t.turns {
					turn := &t.turns[i]
					if turn.cancelling && (id == "" || turn.responseID == id) {
						if pending != nil {
							return
						}
						pending = turn
					}
				}
				if pending != nil {
					pending.cancelling = false
					pending.cancelID = ""
				}
				return
			}
		}
		if id == "" && eventID == "" {
			// A session or input error is not a terminal for an already
			// acknowledged generation. An unbound create can be rejected.
			param := gjson.GetBytes(body, "error.param").String()
			if param == "session" || strings.HasPrefix(param, "session.") || len(t.turns) != 1 {
				return
			}
			if t.turns[0].responseID != "" {
				failure := gjson.GetBytes(body, "error")
				if !relaycommon.UpstreamBalanceInsufficient(failure.Get("code").String(), failure.Get("message").String()) && !relaycommon.UpstreamBalanceInsufficient("", failure.Get("type").String()) {
					return
				}
			}
		}
	}
	var conversation gjson.Result
	if created {
		conversation = gjson.GetBytes(body, "response.conversation_id")
	}
	i := t.matchTurn(id, eventID, conversation)
	if created && i < 0 && len(t.turns) < maxRealtimeTrafficTurns && t.series.enabled() {
		// Server VAD starts a response without a client response.create.
		i = len(t.turns)
		t.turns = append(t.turns, realtimeTurn{start: at})
	}
	if i < 0 {
		return
	}
	turn := &t.turns[i]
	if id != "" {
		turn.responseID = id
	}
	if created {
		if conversation.Exists() {
			turn.detached = conversation.Type == gjson.Null
		}
		return
	}
	if refusal {
		turn.refused = true
		return
	}
	if output {
		if turn.first.IsZero() {
			turn.first = at
		}
		return
	}
	if kind == "response.done" || kind == "response.completed" {
		for _, item := range gjson.GetBytes(body, "response.output").Array() {
			if item.Get(`content.#(type=="refusal")`).Exists() {
				turn.refused = true
			}
			if turn.first.IsZero() && realtimeItemHasOutput(item) {
				turn.first = at
			}
		}
	}
	if turn.responseID != "" {
		if len(t.recent) == maxRealtimeTrafficTurns {
			t.recent = slices.Delete(t.recent, 0, 1)
		}
		t.recent = append(t.recent, turn.responseID)
	}
	success, count := realtimeTerminalOutcome(kind, body)
	if count && !turn.cancelling && !turn.refused {
		t.series.recordWSTurn(turn.start, turn.first, at, success)
	}
	t.turns = slices.Delete(t.turns, i, i+1)
}

func realtimeTerminalOutcome(kind string, body []byte) (bool, bool) {
	stream := relaycommon.NewStreamStatus()
	stream.RequireTerminal()
	stream.SetEndReason(relaycommon.StreamEndReasonDone, nil)
	response := gjson.GetBytes(body, "response")
	status := response.Get("status").String()
	switch {
	case kind == "error" || kind == "response.error" || kind == "response.failed" || status == "failed":
		failure := response.Get("status_details.error")
		if !failure.Exists() {
			failure = response.Get("error")
		}
		if !failure.Exists() {
			failure = gjson.GetBytes(body, "error")
		}
		code := failure.Get("code").String()
		if code == "" {
			code = gjson.GetBytes(body, "code").String()
		}
		message := failure.Get("message").String()
		if message == "" {
			message = gjson.GetBytes(body, "message").String()
		}
		stream.MarkFailed(code, failure.Get("type").String(), int(gjson.GetBytes(body, "status").Int()), message)
	case kind == "response.canceled" || kind == "response.cancelled" || status == "canceled" || status == "cancelled":
		stream.MarkCancelled()
	case kind == "response.incomplete" || status == "incomplete":
		reason := response.Get("status_details.reason").String()
		if reason == "" {
			reason = response.Get("incomplete_details.reason").String()
		}
		stream.MarkIncomplete(reason)
	case status == "" || status == "completed":
		stream.MarkCompleted()
	}
	return relayTrafficOutcome(&relaycommon.RelayInfo{StreamStatus: stream}, nil)
}

// End freezes monitoring before the billing drain. A client or policy close
// discards open turns. Upstream EOF, timeout or write failure loses each one.
func (t *RealtimeTraffic) End(upstreamFailure bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closed = true
	if upstreamFailure {
		at := time.Now()
		for _, turn := range t.turns {
			if !turn.cancelling && !turn.refused {
				t.series.recordWSTurn(turn.start, turn.first, at, false)
			}
		}
	}
	t.turns = nil
}
