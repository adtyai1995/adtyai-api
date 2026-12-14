package common

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/relaykit/dto"
)

type StreamEndReason string

const (
	StreamEndReasonNone        StreamEndReason = ""
	StreamEndReasonDone        StreamEndReason = "done"
	StreamEndReasonTimeout     StreamEndReason = "timeout"
	StreamEndReasonClientGone  StreamEndReason = "client_gone"
	StreamEndReasonScannerErr  StreamEndReason = "scanner_error"
	StreamEndReasonHandlerStop StreamEndReason = "handler_stop"
	StreamEndReasonEOF         StreamEndReason = "eof"
	StreamEndReasonPanic       StreamEndReason = "panic"
	StreamEndReasonPingFail    StreamEndReason = "ping_fail"
)

// ResponseOutcome is the protocol-level result of one response, independent of
// how the transport ended. Adaptors mark it from the events they already parse.
type ResponseOutcome string

const (
	ResponseOutcomeUnknown    ResponseOutcome = ""
	ResponseOutcomeCompleted  ResponseOutcome = "completed"
	ResponseOutcomeFailed     ResponseOutcome = "failed"
	ResponseOutcomeIncomplete ResponseOutcome = "incomplete"
	ResponseOutcomeCancelled  ResponseOutcome = "cancelled"
)

const maxStreamErrorEntries = 20

type StreamErrorEntry struct {
	Message   string
	Timestamp time.Time
}

type StreamStatus struct {
	EndReason StreamEndReason
	EndError  error
	endOnce   sync.Once

	mu         sync.Mutex
	Errors     []StreamErrorEntry
	ErrorCount int

	response            ResponseOutcome
	errorCode           string
	errorType           string
	errorStatus         int
	balanceInsufficient bool
	incompleteReason    string
	expectsTerminal     bool
}

// StreamOutcome holds classification facts only; upstream messages never
// enter it because they may contain credentials or request content.
type StreamOutcome struct {
	EndReason           StreamEndReason
	HasErrors           bool
	ExpectsTerminal     bool
	Response            ResponseOutcome
	ErrorCode           string
	ErrorType           string
	ErrorStatus         int
	BalanceInsufficient bool
	IncompleteReason    string
}

// CandidateTerminals is local to one decoder. Usage frames and repeated
// finishes must not turn the first completed choice into a completed request.
type CandidateTerminals map[int64]candidateState

type candidateState struct{ finished, output bool }

func (seen CandidateTerminals) Observe(index int64, finished, output bool) {
	prior := seen[index]
	seen[index] = candidateState{finished: prior.finished || finished, output: prior.output || output}
}

func (seen CandidateTerminals) Finish(info *RelayInfo) {
	status := info.StreamStatus
	status.RequireTerminal()
	if status.ResponseFailed() || status.HasErrors() || !status.IsNormalEnd() {
		return
	}
	if len(seen) < info.RequestedCandidates() {
		status.MarkFailed("missing_candidate_terminal", "upstream_error", 0)
		return
	}
	for index := range len(seen) {
		candidate := seen[int64(index)]
		if !candidate.finished {
			status.MarkFailed("missing_candidate_terminal", "upstream_error", 0)
			return
		}
		if !candidate.output && !info.PerformanceBusinessRejection {
			status.MarkFailed("missing_candidate_output", "upstream_error", 0)
			return
		}
	}
	status.MarkCompleted()
}

func (info *RelayInfo) RequestedCandidates() int {
	var count *int
	switch req := info.Request.(type) {
	case *dto.GeneralOpenAIRequest:
		count = req.N
	case *dto.GeminiChatRequest:
		count = req.GenerationConfig.CandidateCount
	}
	if count != nil && *count > 1 {
		return *count
	}
	return 1
}

// A complete HTTP body can still describe a failed or cancelled generation.
func (info *RelayInfo) HTTPResponseStatus() *StreamStatus {
	if info.StreamStatus == nil {
		info.StreamStatus = NewStreamStatus()
		info.StreamStatus.SetEndReason(StreamEndReasonDone, nil)
	}
	return info.StreamStatus
}

func NewStreamStatus() *StreamStatus {
	return &StreamStatus{}
}

func (s *StreamStatus) SetEndReason(reason StreamEndReason, err error) {
	if s == nil {
		return
	}
	s.endOnce.Do(func() {
		s.EndReason = reason
		s.EndError = err
	})
}

func (s *StreamStatus) RecordError(msg string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ErrorCount++
	if len(s.Errors) < maxStreamErrorEntries {
		s.Errors = append(s.Errors, StreamErrorEntry{
			Message:   msg,
			Timestamp: time.Now(),
		})
	}
}

// RequireTerminal declares that the protocol always ends with an explicit
// terminal event, so a stream that ends without one was cut short.
func (s *StreamStatus) RequireTerminal() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expectsTerminal = true
}

// MarkCompleted, MarkIncomplete and MarkCancelled keep the first terminal seen;
// MarkFailed always wins because an error after completion is still a failure.
func (s *StreamStatus) MarkCompleted() {
	s.markTerminal(ResponseOutcomeCompleted, "")
}

func (s *StreamStatus) MarkIncomplete(reason string) {
	s.markTerminal(ResponseOutcomeIncomplete, reason)
}

func (s *StreamStatus) MarkCancelled() {
	s.markTerminal(ResponseOutcomeCancelled, "")
}

func (s *StreamStatus) markTerminal(outcome ResponseOutcome, incompleteReason string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.response != ResponseOutcomeUnknown {
		return
	}
	s.response = outcome
	s.incompleteReason = incompleteReason
}

// UpstreamBalanceInsufficient recognizes provider billing errors even when the
// provider wraps them in a generic invalid_request_error.
func UpstreamBalanceInsufficient(code, message string) bool {
	code = strings.ToLower(code)
	message = strings.ToLower(message)
	for _, marker := range []string{"insufficient_balance", "balance_insufficient", "insufficient_quota", "insufficient funds", "insufficient balance", "balance is insufficient", "balance not enough", "not enough balance", "insufficient credits", "credit balance is too low", "余额不足", "额度不足"} {
		if strings.Contains(code, marker) || strings.Contains(message, marker) {
			return true
		}
	}
	return false
}

// MarkFailed records a protocol failure. Empty details never erase details
// recorded earlier, so a bare error envelope keeps the structured error.
// Reduce optional upstream messages to a classification bit without retaining them.
func (s *StreamStatus) MarkFailed(code, errorType string, status int, message ...string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.response = ResponseOutcomeFailed
	for _, text := range message {
		if UpstreamBalanceInsufficient(code, text) {
			s.balanceInsufficient = true
			break
		}
	}
	if code != "" {
		s.errorCode = code
	}
	if errorType != "" {
		s.errorType = errorType
	}
	if status != 0 {
		s.errorStatus = status
	}
}

func (s *StreamStatus) ResponseOutcome() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return string(s.response)
}

func (s *StreamStatus) ResponseFailed() bool {
	return s.ResponseOutcome() == string(ResponseOutcomeFailed)
}

func (s *StreamStatus) OutcomeSnapshot() StreamOutcome {
	if s == nil {
		return StreamOutcome{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return StreamOutcome{
		EndReason:           s.EndReason,
		HasErrors:           s.ErrorCount > 0,
		ExpectsTerminal:     s.expectsTerminal,
		Response:            s.response,
		ErrorCode:           s.errorCode,
		ErrorType:           s.errorType,
		ErrorStatus:         s.errorStatus,
		BalanceInsufficient: s.balanceInsufficient,
		IncompleteReason:    s.incompleteReason,
	}
}

func (s *StreamStatus) HasErrors() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ErrorCount > 0
}

func (s *StreamStatus) TotalErrorCount() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ErrorCount
}

func (s *StreamStatus) IsNormalEnd() bool {
	if s == nil {
		return true
	}
	return s.EndReason == StreamEndReasonDone ||
		s.EndReason == StreamEndReasonEOF ||
		s.EndReason == StreamEndReasonHandlerStop
}

func (s *StreamStatus) Summary() string {
	if s == nil {
		return "StreamStatus<nil>"
	}
	b := &strings.Builder{}
	fmt.Fprintf(b, "reason=%s", s.EndReason)
	if s.EndError != nil {
		fmt.Fprintf(b, " end_error=%q", s.EndError.Error())
	}
	s.mu.Lock()
	if s.ErrorCount > 0 {
		fmt.Fprintf(b, " soft_errors=%d", s.ErrorCount)
	}
	s.mu.Unlock()
	return b.String()
}
