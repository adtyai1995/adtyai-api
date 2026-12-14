package service

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
)

// DecideRelayRetry is the single retry decision for relay attempts. The reason
// is recorded in the request policy decision events of the log details.
func DecideRelayRetry(c *gin.Context, err *types.NewAPIError, hasAlternativeChannel bool) PolicyDecision {
	if err == nil {
		return PolicyDecision{Action: "stop", Reason: "request_completed", Source: "system"}
	}
	if isClientCancellationError(c, err) {
		return PolicyDecision{Action: "stop", Reason: "client_cancelled", Source: "client"}
	}
	if ShouldSkipRetryAfterChannelAffinityFailure(c) {
		source := RequestPolicy(c).SessionModeSource
		if source == "" {
			source = "session_rule"
		}
		return PolicyDecision{Action: "stop", Reason: "strict_session", Source: source}
	}
	if GetChannelConstraints(c).SuppressesRetry() {
		return PolicyDecision{Action: "stop", Reason: "pinned_channel", Source: "channel_constraint"}
	}
	if types.IsChannelError(err) {
		if !hasAlternativeChannel {
			return PolicyDecision{Action: "stop", Reason: "channel_retry_rounds_exhausted", Source: "routing"}
		}
		return PolicyDecision{Action: "retry", Reason: "channel_error", Source: "system"}
	}
	if types.IsSkipRetryError(err) {
		return PolicyDecision{Action: "stop", Reason: "non_retryable_error", Source: "system"}
	}
	if RelayErrorSource(err) == "local" {
		return PolicyDecision{Action: "stop", Reason: "local_rejection", Source: "system"}
	}
	code := err.OriginalStatusCode
	if code == 0 {
		code = err.StatusCode
	}
	if code != http.StatusTooManyRequests && isUpstreamBalanceInsufficient(err) {
		return PolicyDecision{Action: "stop", Reason: "upstream_balance_insufficient", Source: "upstream"}
	}
	if !hasAlternativeChannel {
		return PolicyDecision{Action: "stop", Reason: "channel_retry_rounds_exhausted", Source: "routing"}
	}
	return PolicyDecision{Action: "retry", Reason: "upstream_error", Source: "routing"}
}

func isUpstreamBalanceInsufficient(err *types.NewAPIError) bool {
	if err == nil {
		return false
	}
	if _, ok := errors.AsType[upstreamBalanceFailure](err); ok {
		return true
	}
	if upstream, ok := err.RelayError.(types.OpenAIError); ok && upstreamBalanceInsufficient("", upstream.Type) {
		return true
	}
	return upstreamBalanceInsufficient(string(err.GetErrorCode()), err.Error())
}

func upstreamBalanceInsufficient(code, message string) bool {
	code = strings.ToLower(code)
	message = strings.ToLower(message)
	for _, marker := range []string{"insufficient_balance", "balance_insufficient", "insufficient_quota", "insufficient funds", "insufficient balance", "balance is insufficient", "balance not enough", "not enough balance", "insufficient credits", "credit balance is too low", "余额不足", "额度不足"} {
		if strings.Contains(code, marker) || strings.Contains(message, marker) {
			return true
		}
	}
	return false
}

func ProcessChannelError(c *gin.Context, channelError types.ChannelError, err *types.NewAPIError, relayInfo *relaycommon.RelayInfo) {
	if err == nil {
		return
	}
	canceled := isClientCancellationError(c, err)
	upstreamURLs := common.UpstreamAddresses(c)
	if canceled {
		logger.LogWarn(c, common.LogText("request canceled by client (channel #%d, status code: %d): %s", channelError.ChannelId, err.StatusCode, common.LocalLogPreview(err.MaskSensitiveErrorWithStatusCode(upstreamURLs...))))
	} else {
		logger.LogError(c, common.LogText("channel error (channel #%d, status code: %d): %s", channelError.ChannelId, err.StatusCode, common.LocalLogPreview(err.MaskSensitiveErrorWithStatusCode(upstreamURLs...))))
	}
	if !canceled && ShouldDisableChannel(err) && channelError.AutoBan {
		reason := err.MaskSensitiveErrorWithStatusCode(upstreamURLs...)
		// Persist the status before the next retry can choose this channel again.
		// Notifications remain asynchronous and do not delay failover.
		if disableChannelStatus(channelError, reason) {
			common.Go(func() { notifyChannelDisabled(channelError, reason) })
		}
	}

	if constant.ErrorLogEnabled && types.IsRecordErrorLog(err) {
		userId := c.GetInt("id")
		tokenName := c.GetString("token_name")
		modelName := c.GetString("original_model")
		tokenId := c.GetInt("token_id")
		userGroup := c.GetString("group")
		other := model.NewLogOther()
		if c.Request != nil && c.Request.URL != nil {
			other.SetPublic("request_path", c.Request.URL.Path)
		}
		other.SetPublic("error_type", err.GetErrorType())
		other.SetPublic("error_code", err.GetErrorCode())
		other.SetPublic("status_code", err.StatusCode)
		AppendRelayLogAdminInfo(c, relayInfo, other)
		AppendResponseModelLogInfo(relayInfo, other)
		AppendTaskPluginContextAuditInfo(c, other)
		startTime := common.GetContextKeyTime(c, constant.ContextKeyRequestStartTime)
		if startTime.IsZero() {
			startTime = time.Now()
		}
		useTimeSeconds := int(time.Since(startTime).Seconds())
		model.RecordErrorLog(c, userId, channelError.ChannelId, modelName, tokenName, err.MaskSensitiveErrorWithStatusCode(upstreamURLs...), tokenId, useTimeSeconds, common.GetContextKeyBool(c, constant.ContextKeyIsStream), userGroup, other)
	}
}
