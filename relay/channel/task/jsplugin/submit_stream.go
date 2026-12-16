package jsplugin

import (
	"context"
	"fmt"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/gin-gonic/gin"
)

// submitEventStream is how one SSE submission is read: client, when set, is
// the client of a native route, which receives every upstream event as it
// arrives, and frameLimit bounds each event.
type submitEventStream struct {
	client     *gin.Context
	frameLimit int64
}

// readSubmitEvents owns only SSE framing and bounded JSON state. The plugin
// interprets data, accumulates provider output and decides when it is
// complete. On a native route each event also reaches the client as the
// vendor sent it, before the plugin reads it. Only the plugin's explicit
// completion confirms a result. EOF, heartbeat writes, partial output and
// parser failures leave accepted work ambiguous, retaining its reservation
// for review or the independent timeout sweep. Partial state is never
// published as a completed task.
func (a *TaskAdaptor) readSubmitEvents(parent context.Context, resp *http.Response, driverContext map[string]any, stream submitEventStream) (any, error) {
	mediaType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || mediaType != "text/event-stream" {
		return nil, fmt.Errorf("expected a text/event-stream submit response")
	}
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	stopClose := context.AfterFunc(ctx, func() { _ = resp.Body.Close() })
	defer stopClose()
	idleTimeout := time.Duration(constant.StreamingTimeout) * time.Second
	if idleTimeout <= 0 {
		idleTimeout = 30 * time.Second
	}
	timer := time.AfterFunc(idleTimeout, func() { cancel(fmt.Errorf("task submit stream idle timeout")) })
	defer timer.Stop()

	scanner := helper.NewStreamScanner(resp.Body, int(stream.frameLimit)+1)
	streamStateLimit := max(int(stream.frameLimit), maxTaskPluginPersistedJSONBytes)
	hook := "parseSubmitEvent"
	var accumulated *pluginruntime.JSONState
	if pluginruntime.UsesSubmitEventDelta(a.plugin.Meta, a.plugin.Engine) {
		hook = "parseSubmitEventDelta"
		accumulated = pluginruntime.NewJSONState(streamStateLimit)
	}
	var state any
	var data []string
	var eventName, lastID string
	var frame strings.Builder
	relayed, completed := false, false
	var readErr error
	frameBytes := 0
	firstLine := true
	for scanner.Scan() {
		if readErr = context.Cause(ctx); readErr != nil {
			break
		}
		timer.Reset(idleTimeout)
		line := scanner.Text()
		if firstLine {
			line = strings.TrimPrefix(line, "\ufeff")
			firstLine = false
		}
		frameBytes += len(line) + 1
		if int64(frameBytes) > stream.frameLimit {
			readErr = fmt.Errorf("task submit SSE event exceeds size limit")
			break
		}
		if stream.client != nil {
			frame.WriteString(line)
			frame.WriteByte('\n')
		}
		if line != "" {
			field, value, _ := strings.Cut(line, ":")
			value, _ = strings.CutPrefix(value, " ")
			switch field {
			case "data":
				data = append(data, value)
			case "event":
				eventName = value
			case "id":
				if !strings.ContainsRune(value, '\x00') {
					lastID = value
				}
			}
			continue
		}
		frameBytes = 0
		if stream.client != nil {
			relaySubmitEvent(stream.client, frame.String())
			frame.Reset()
			relayed = true
		}
		if len(data) == 0 {
			eventName = ""
			continue
		}
		if eventName == "" {
			eventName = "message"
		}
		event := map[string]any{"event": eventName, "id": lastID, "data": strings.Join(data, "\n")}
		value, err := a.plugin.Engine.Call(ctx, hook, driverContext, event, state)
		if err != nil {
			readErr = err
			break
		}
		result, ok := value.(map[string]any)
		if !ok {
			readErr = fmt.Errorf("%s must return an object", hook)
			break
		}
		nextState, hasState := result["state"]
		done, hasDone := result["done"].(bool)
		if !hasState || !hasDone {
			readErr = fmt.Errorf("%s must return state and a boolean done", hook)
			break
		}
		encoded, err := common.Marshal(nextState)
		if err != nil {
			readErr = fmt.Errorf("invalid submit stream state: %w", err)
			break
		}
		if accumulated != nil {
			if len(result) != 3 {
				readErr = fmt.Errorf("parseSubmitEventDelta must return only changes, state and done")
				break
			}
			// Control state is separate from the full result and is the only
			// snapshot passed back to JS on the next event.
			if len(encoded) > 64<<10 {
				readErr = fmt.Errorf("task submit stream control state exceeds size limit")
				break
			}
			if err = accumulated.Apply(ctx, result["changes"]); err != nil {
				readErr = fmt.Errorf("invalid submit stream changes: %w", err)
				accumulated, state = nil, nil
				break
			}
		} else if len(encoded) > streamStateLimit {
			readErr = fmt.Errorf("task submit stream state exceeds size limit")
			break
		}
		// Keep the exact encoded-byte limit above. Plain JSON state goes back
		// to the next event as is; codec-specific values (for example exported
		// typed arrays) retain the old normalization.
		if isPlainJSONValue(nextState, 0) {
			state = nextState
		} else {
			var decoded any
			if err = common.Unmarshal(encoded, &decoded); err != nil {
				readErr = err
				break
			}
			state = decoded
		}
		if done {
			completed = true
			break
		}
		data = nil
		eventName = ""
	}
	if !completed && readErr == nil {
		readErr = context.Cause(ctx)
	}
	if !completed && readErr == nil && scanner.Err() != nil {
		readErr = fmt.Errorf("read task submit stream: %w", scanner.Err())
	}
	result := state
	if accumulated != nil {
		var valueErr error
		if result, valueErr = accumulated.Value(); valueErr != nil && readErr == nil {
			readErr = valueErr
		}
	}
	if readErr == nil && completed {
		return result, nil
	}
	if readErr == nil {
		readErr = fmt.Errorf("task submit stream ended before the plugin reported completion")
	}
	if relayed {
		// The client's stream is cut off rather than closed, so a downstream
		// gateway relaying it keeps its reservation too.
		_ = http.NewResponseController(stream.client.Writer).SetWriteDeadline(time.Now())
	}
	return nil, readErr
}

// relaySubmitEvent writes one upstream SSE event, as the vendor framed it, to
// the client of a native route. The first event commits a 200 event-stream
// response; a client that has left only misses the rest.
func relaySubmitEvent(c *gin.Context, frame string) {
	helper.SetEventStreamHeaders(c)
	_, _ = c.Writer.WriteString(frame)
	c.Writer.Flush()
}
