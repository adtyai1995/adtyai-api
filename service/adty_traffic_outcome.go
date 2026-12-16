package service

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/gin-gonic/gin"
)

// Parse the immutable settings document once per change, outside the options lock.
type trafficTargets struct {
	raw, catalog string
	groups       map[string]bool
}

var enabledTrafficTargets atomic.Pointer[trafficTargets]

func (s trafficSeries) enabled() bool {
	settings := console_setting.GetConsoleSetting()
	if !settings.UptimeKumaEnabled || !settings.TrafficEnabled || s.group == "" || s.model == "" {
		return false
	}
	targets := enabledTrafficTargets.Load()
	if targets == nil || targets.raw != settings.UptimeKumaGroups || targets.catalog != settings.OfficialStatusSources {
		targets = &trafficTargets{raw: settings.UptimeKumaGroups, catalog: settings.OfficialStatusSources, groups: make(map[string]bool)}
		for _, g := range console_setting.ParseMonitorGroups(targets.raw, targets.catalog) {
			if !g.IsEnabled() || (g.MonitorMode != "traffic" && g.MonitorMode != "hybrid") {
				continue
			}
			// Scope selects a view, not the collection filter. Both views need
			// the same population if the operator changes models mid-window.
			targets.groups[effectiveProbeGroupKey(g)] = true
		}
		enabledTrafficTargets.Store(targets)
	}
	return targets.groups[s.group]
}

func requestTrafficSeries(c *gin.Context, group, name string) trafficSeries {
	site := AdtyRequestSiteID(c)
	if site == 0 {
		site = common.GetContextKeyInt(c, constant.ContextKeyUserSiteId)
	}
	return trafficSeries{site, group, name}
}

func (s trafficSample) finishRequest(c *gin.Context) {
	if !s.enabled() || (c.Request != nil && errors.Is(c.Request.Context().Err(), context.Canceled)) {
		return
	}
	RequestPolicy(c).trafficOnce.Do(s.record)
}

// RecordRouteMissTraffic never waits for an extra database lookup before
// returning a routing error. The request has already exhausted its candidates.
func RecordRouteMissTraffic(c *gin.Context, group, name string) {
	if c.Request != nil && errors.Is(c.Request.Context().Err(), context.Canceled) {
		return
	}
	RequestPolicy(c).trafficOnce.Do(func() {
		requestTrafficSeries(c, group, name).recordRouteMiss(time.Now())
	})
}

// RecordUnavailableTraffic records a final routing or submission failure before
// a response or durable task exists. Access checks and retries do not enter it.
func RecordUnavailableTraffic(c *gin.Context, group, name string) {
	s := trafficSample{trafficSeries: requestTrafficSeries(c, group, name), at: time.Now()}
	s.finishRequest(c)
}

func trafficFailure(status int, code, typ string) bool {
	if status == 499 || code == string(types.ErrorCodeRequestCancelled) {
		return false
	}
	if upstreamBalanceInsufficient(code, typ) {
		return true
	}
	_, count := ClassifyAdtyGroupProbeOutcome(AdtyGroupProbeResult{StatusCode: status, ErrorCode: code, ErrorType: typ})
	return count
}

// relayTrafficOutcome uses the final attempt's protocol outcome even if SSE
// headers have already committed HTTP 200. It returns (success, count).
func relayTrafficOutcome(info *relaycommon.RelayInfo, apiErr *types.NewAPIError) (bool, bool) {
	if info.PerformanceBusinessRejection || info.IsPlayground || info.IsChannelTest {
		return false, false
	}
	stream := info.StreamStatus
	outcome := stream.OutcomeSnapshot()
	switch {
	case outcome.EndReason == relaycommon.StreamEndReasonClientGone,
		outcome.EndReason == relaycommon.StreamEndReasonPingFail,
		outcome.Response == relaycommon.ResponseOutcomeCancelled:
		return false, false
	case outcome.Response == relaycommon.ResponseOutcomeIncomplete:
		switch outcome.IncompleteReason {
		case "max_output_tokens", "max_tokens", "content_filter", "safety":
			return false, false
		}
		return false, true
	case outcome.Response == relaycommon.ResponseOutcomeFailed:
		if outcome.ErrorStatus == 499 || outcome.ErrorCode == string(types.ErrorCodeRequestCancelled) {
			return false, false
		}
		return false, outcome.BalanceInsufficient || trafficFailure(outcome.ErrorStatus, outcome.ErrorCode, outcome.ErrorType)
	}
	// Settlement runs after delivery. A local write error must not erase a
	// completed HTTP response or hide a stream that ended on disconnect.
	if apiErr != nil && apiErr.GetErrorType() == types.ErrorTypeNewAPIError && apiErr.GetErrorCode() == types.ErrorCodeUpdateDataError &&
		(!info.TrafficResponseTime.IsZero() || stream != nil) {
		apiErr = nil
	}
	if apiErr != nil {
		if apiErr.GetErrorCode() == types.ErrorCodeGetChannelFailed || types.IsChannelError(apiErr) {
			return false, true
		}
		if RelayErrorSource(apiErr) == "local" || errors.Is(apiErr, context.Canceled) {
			return false, false
		}
		typ := string(apiErr.GetErrorType())
		if upstream, ok := apiErr.RelayError.(types.OpenAIError); ok {
			typ = upstream.Type
		}
		status := apiErr.OriginalStatusCode
		if status == 0 {
			status = apiErr.StatusCode
		}
		return false, status != 499 && (isUpstreamBalanceInsufficient(apiErr) || trafficFailure(status, string(apiErr.GetErrorCode()), typ))
	}
	if stream == nil {
		return true, true
	}
	success := stream.IsNormalEnd() && !outcome.HasErrors && (outcome.Response == relaycommon.ResponseOutcomeCompleted || (!outcome.ExpectsTerminal && outcome.Response == relaycommon.ResponseOutcomeUnknown))
	return success, true
}

// RecordRelayTraffic runs once after retry decisions, independently of billing
// and request-policy log generation (both can occur before stream completion).
func RecordRelayTraffic(c *gin.Context, info *relaycommon.RelayInfo, apiErr *types.NewAPIError) {
	if RealtimeTrafficStarted(c) {
		return
	}
	success, count := relayTrafficOutcome(info, apiErr)
	if !count {
		return
	}
	// The same timestamp drives the minute bucket and the recovery streak.
	completed := info.TrafficResponseTime
	if completed.IsZero() {
		completed = time.Now()
	}
	s := trafficSample{trafficSeries: requestTrafficSeries(c, info.UsingGroup, info.OriginModelName), at: completed, success: success}
	if success && !info.StartTime.IsZero() {
		end := info.TrafficResponseTime
		switch {
		case info.ImageOutput || info.RelayMode == relayconstant.RelayModeImagesGenerations || info.RelayMode == relayconstant.RelayModeImagesEdits:
			s.kind = "image"
		case info.IsStream:
			s.kind, end = "ttft", info.TrafficFirstOutputTime
		default:
			s.kind = "response"
		}
		if end.After(info.StartTime) && !end.After(completed) {
			s.ms = float64(end.Sub(info.StartTime)) / float64(time.Millisecond)
		}
	}
	s.finishRequest(c)
}

// RecordTaskSubmitFailure handles only the final unsuccessful submission. A
// queued task, including an accepted job with a disconnected client, belongs to
// the winner of its durable terminal transition.
func RecordTaskSubmitFailure(c *gin.Context, info *relaycommon.RelayInfo, err *dto.TaskError) {
	if info.IsPlayground || err == nil {
		return
	}
	switch err.Code {
	case "get_channel_failed", "setup_locked_channel_failed", "plugin_submit_response_invalid", "fail_to_fetch_task":
	default:
		if err.LocalError || err.Code == "build_request_failed" {
			return
		}
	}
	// A lost insert after ambiguous upstream acceptance leaves a durable
	// operation for manual review. Its eventual decision owns the sample.
	if session, ok := info.Billing.(*BillingSession); ok && session.operationKey != "" && c.GetBool("task_submit_ambiguous") {
		return
	}
	code, typ := err.Code, ""
	if err.Code == "fail_to_fetch_task" {
		code, typ = taskUpstreamError([]byte(err.Message))
	}
	if !taskTrafficFailure(err.StatusCode, code, typ) || errors.Is(err.Error, context.Canceled) {
		return
	}
	RecordUnavailableTraffic(c, info.UsingGroup, info.OriginModelName)
}

// Protocol and action describe the output. Model names can refer to input
// images or a family (Jimeng) that also generates video.
func taskTrafficLatencyKind(task *model.Task, plugin, name string) string {
	kind := task.RequestedMediaKind()
	switch {
	case kind == "image":
		return "image"
	case kind == "video", strings.HasSuffix(strings.ToLower(task.Action), "_to_3d"), plugin == "jimeng":
		return "task"
	case isAdtyImageModel(name):
		return "image"
	default:
		return "task"
	}
}

func taskTrafficTime(stamp int64) time.Time {
	if stamp <= 0 {
		return time.Time{}
	}
	if stamp >= 1e12 {
		return time.UnixMilli(stamp)
	}
	return time.Unix(stamp, 0)
}

func (s trafficSample) recordTask(submit, finish int64, start time.Time) {
	s.at = time.Now()
	// Only polled tasks need the stored clock. Immediate submissions retain
	// the request's sub-second timing even when both stored times are equal.
	if start.IsZero() {
		start = taskTrafficTime(submit)
		end := taskTrafficTime(finish)
		if !end.IsZero() && !end.Before(start) && !end.After(s.at) {
			s.at = end
		} else if finish != 0 {
			// Conflicting timestamps establish an outcome at observation,
			// but cannot establish a duration.
			start = time.Time{}
		}
	}
	if s.success && !start.IsZero() && s.at.After(start) {
		s.ms = float64(s.at.Sub(start)) / float64(time.Millisecond)
	}
	s.record()
}

// RecordTerminalTaskTraffic is called after a terminal insert or a winning CAS,
// never on readback, delivery, or settlement recovery. Immediate submissions use
// the original high-resolution request start, including retries.
func RecordTerminalTaskTraffic(task *model.Task, start time.Time) {
	if task.PrivateData.TrafficOutcomeExcluded {
		return
	}
	if task.Status != model.TaskStatusSuccess && task.Status != model.TaskStatusFailure {
		return
	}
	if task.Platform == constant.TaskPlatformMidjourney {
		recordMidjourneyTaskTraffic(task)
		return
	}
	series := trafficSeries{group: task.Group, model: taskModelName(task)}
	bc := task.PrivateData.BillingContext
	// Legacy rows without a billing context carry no site attribution.
	if bc == nil {
		return
	}
	series.site = bc.SiteId
	if bc.PriceSnapshot != nil {
		if series.site == 0 {
			series.site = bc.PriceSnapshot.SiteId
		}
		if series.group == "" {
			series.group = bc.PriceSnapshot.BillingGroup
		}
		if series.model == "" {
			series.model = bc.PriceSnapshot.ModelName
		}
	}
	if !series.enabled() {
		return
	}
	plugin := taskTrafficPluginKey(task)
	success, count := taskTrafficOutcome(task, plugin)
	if !count {
		return
	}
	s := trafficSample{trafficSeries: series, success: success}
	if success {
		s.kind = taskTrafficLatencyKind(task, plugin, series.model)
	}
	s.recordTask(task.SubmitTime, task.FinishTime, start)
}

// A zero code is possible on older rows without a submission snapshot.
func rejectedMJSubmission(code int) bool {
	return code != 0 && !model.AcceptedMidjourneyCode(code)
}

// The independent timeout sweep receives a unified task, including jobs
// retained solely for billing reconciliation after a submission error.
func recordMidjourneyTaskTraffic(task *model.Task) {
	billing := task.PrivateData.MidjourneyBilling
	if billing == nil {
		return
	}
	var submission model.MidjourneySubmission
	if len(task.Data) > 0 && common.Unmarshal(task.Data, &submission) != nil {
		return
	}
	RecordMidjourneyTraffic(&model.Midjourney{
		Code: submission.Code, TrafficExcluded: submission.TrafficExcluded,
		BillingPriceSnapshot: billing.BillingPriceSnapshot, BillingSiteId: billing.BillingSiteId,
		Action: task.Action, Status: string(task.Status), SubmitTime: task.SubmitTime, FinishTime: task.FinishTime,
	})
}

func RecordMidjourneyTraffic(task *model.Midjourney) {
	if task.TrafficExcluded || rejectedMJSubmission(task.Code) || (task.Status != model.TaskStatusSuccess && task.Status != model.TaskStatusFailure) {
		return
	}
	price := model.DecodeRequestPriceSnapshot(task.BillingPriceSnapshot)
	if price == nil {
		return
	}
	series := trafficSeries{task.BillingSiteId, price.BillingGroup, price.ModelName}
	if series.site == 0 {
		series.site = price.SiteId
	}
	if series.model == "" {
		series.model = CovertMjpActionToModelName(task.Action)
	}
	if !series.enabled() {
		return
	}
	s := trafficSample{trafficSeries: series, success: task.Status == model.TaskStatusSuccess, kind: "image"}
	if task.Action == constant.MjActionVideo {
		s.kind = "task"
	}
	s.recordTask(task.SubmitTime, task.FinishTime, time.Time{})
}
