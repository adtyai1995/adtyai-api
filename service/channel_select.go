package service

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

func GetChannelConstraints(c *gin.Context) *dto.ChannelConstraints {
	if c == nil {
		return &dto.ChannelConstraints{}
	}
	if existing, ok := common.GetContextKeyType[*dto.ChannelConstraints](c, constant.ContextKeyChannelConstraints); ok && existing != nil {
		return existing
	}
	constraints := &dto.ChannelConstraints{}
	common.SetContextKey(c, constant.ContextKeyChannelConstraints, constraints)
	return constraints
}

func AppendTaskPluginIdentityFilter(c *gin.Context, pluginKey string) {
	if c == nil {
		return
	}
	channelTypes, pluginKeys := pinnedTaskPluginIdentities(c, pluginKey)
	GetChannelConstraints(c).AddFilter(dto.ChannelFilter{
		Kind:                   dto.FilterTaskPluginIdentity,
		TaskPluginKey:          pluginKey,
		TaskPluginChannelTypes: channelTypes,
		TaskPluginKeys:         pluginKeys,
	})
}

const ginKeyFailedChannelIDs = "failed_channel_ids"

// MarkChannelFailedForRequest records a channel that failed within the current
// request so subsequent failover retries never select it again.
func MarkChannelFailedForRequest(c *gin.Context, channelID int) {
	if c == nil || channelID <= 0 {
		return
	}
	var failed map[int]struct{}
	if existing, ok := c.Get(ginKeyFailedChannelIDs); ok {
		if m, ok := existing.(map[int]struct{}); ok && m != nil {
			failed = m
		}
	}
	if failed == nil {
		failed = make(map[int]struct{}, 4)
		c.Set(ginKeyFailedChannelIDs, failed)
	}
	failed[channelID] = struct{}{}
}

// GetFailedChannelIDsForRequest returns the set of channel IDs that already
// failed in the current request, or nil if none.
func GetFailedChannelIDsForRequest(c *gin.Context) map[int]struct{} {
	if c == nil {
		return nil
	}
	existing, ok := c.Get(ginKeyFailedChannelIDs)
	if !ok {
		return nil
	}
	failed, ok := existing.(map[int]struct{})
	if !ok || len(failed) == 0 {
		return nil
	}
	return failed
}

// MarkChannelFailoverSwitched marks that this request has switched away from a
// failed or cooling channel so channel-bound sticky headers (such as
// X-Codex-Turn-State) can be stripped before forwarding to the new upstream.
func MarkChannelFailoverSwitched(c *gin.Context) {
	if c == nil {
		return
	}
	common.SetContextKey(c, constant.ContextKeyChannelFailoverSwitched, true)
}

// IsChannelFailoverSwitched reports whether the request has switched channels
// due to a failure or cooldown avoidance.
func IsChannelFailoverSwitched(c *gin.Context) bool {
	if c == nil {
		return false
	}
	return common.GetContextKeyBool(c, constant.ContextKeyChannelFailoverSwitched)
}

type RetryParam struct {
	Ctx             *gin.Context
	TokenGroup      string
	ModelName       string
	RequestPath     string
	Retry           *int
	PreferMaxWeight bool
	resetNextTry    bool
}

func (p *RetryParam) GetRetry() int {
	if p.Retry == nil {
		return 0
	}
	return *p.Retry
}

func (p *RetryParam) SetRetry(retry int) {
	p.Retry = &retry
}

func (p *RetryParam) IncreaseRetry() {
	if p.resetNextTry {
		p.resetNextTry = false
		return
	}
	if p.Retry == nil {
		p.Retry = new(int)
	}
	*p.Retry++
}

func (p *RetryParam) ResetRetryNextTry() {
	p.resetNextTry = true
}

// CacheGetRandomSatisfiedChannel tries to get a random channel that satisfies the requirements.
// 尝试获取一个满足要求的随机渠道。
//
// For "auto" tokenGroup with cross-group Retry enabled:
// 对于启用了跨分组重试的 "auto" tokenGroup：
//
//   - Each group will exhaust all its priorities before moving to the next group.
//     每个分组会用完所有优先级后才会切换到下一个分组。
//
//   - Uses ContextKeyAutoGroupIndex to track current group index.
//     使用 ContextKeyAutoGroupIndex 跟踪当前分组索引。
//
//   - Uses ContextKeyAutoGroupRetryIndex to track the global Retry count when current group started.
//     使用 ContextKeyAutoGroupRetryIndex 跟踪当前分组开始时的全局重试次数。
//
//   - priorityRetry = Retry - startRetryIndex, represents the priority level within current group.
//     priorityRetry = Retry - startRetryIndex，表示当前分组内的优先级级别。
//
//   - When GetRandomSatisfiedChannel returns nil (priorities exhausted), moves to next group.
//     当 GetRandomSatisfiedChannel 返回 nil（优先级用完）时，切换到下一个分组。
//
// Example flow (2 groups, each with 2 priorities, RetryTimes=3):
// 示例流程（2个分组，每个有2个优先级，RetryTimes=3）：
//
//	Retry=0: GroupA, priority0 (startRetryIndex=0, priorityRetry=0)
//	         分组A, 优先级0
//
//	Retry=1: GroupA, priority1 (startRetryIndex=0, priorityRetry=1)
//	         分组A, 优先级1
//
//	Retry=2: GroupA exhausted → GroupB, priority0 (startRetryIndex=2, priorityRetry=0)
//	         分组A用完 → 分组B, 优先级0
//
//	Retry=3: GroupB, priority1 (startRetryIndex=2, priorityRetry=1)
//	         分组B, 优先级1
func CacheGetRandomSatisfiedChannel(param *RetryParam) (*model.Channel, string, error) {
	var channel *model.Channel
	var err error
	selectGroup := param.TokenGroup
	filters := GetChannelConstraints(param.Ctx).Filters
	excludeIDs := GetFailedChannelIDsForRequest(param.Ctx)
	coolingIDs := GetCoolingChannelIDs()
	preferMaxWeight := param.PreferMaxWeight || len(excludeIDs) > 0 || param.GetRetry() > 0
	affinityRetryOffset := 0
	if param.Ctx != nil {
		affinityRetryOffset = param.Ctx.GetInt(ginKeyChannelAffinityRetryOffset)
	}

	if param.TokenGroup == "auto" {
		// GAP-P2-07: Legacy "auto" group is retired; reject legacy auto keys fail-closed.
		return nil, selectGroup, errors.New("auto group has been retired; select a specific group")
	} else {
		if !SelectedBillingGroupAllowed(param.Ctx, param.TokenGroup, param.ModelName) {
			return nil, param.TokenGroup, nil
		}
		channel, err = model.SelectSatisfiedChannel(
			param.TokenGroup,
			param.ModelName,
			model.ChannelSelectOptions{
				Retry:           max(param.GetRetry()-affinityRetryOffset, 0),
				Filters:         filters,
				ExcludeIDs:      excludeIDs,
				CoolingIDs:      coolingIDs,
				PreferMaxWeight: preferMaxWeight,
			},
		)
		if err != nil {
			return nil, param.TokenGroup, err
		}
	}
	return channel, selectGroup, nil
}

func pinnedTaskPluginIdentities(c *gin.Context, expected string) ([]int, []string) {
	if c == nil || expected == "" {
		return nil, nil
	}
	if value, exists := c.Get(jsplugin.ContextKeyPinnedEndpoint); exists {
		pinned, ok := value.(jsplugin.PinnedEndpoint)
		if ok && pinned.Generation != nil && len(pinned.Candidates) > 1 {
			expectedFound := false
			channelTypes := make([]int, 0, len(pinned.Candidates))
			pluginKeys := make([]string, 0, len(pinned.Candidates))
			seen := make(map[int]struct{}, len(pinned.Candidates))
			for _, candidate := range pinned.Candidates {
				if candidate.Plugin == nil {
					continue
				}
				if candidate.Plugin.Meta.Key == expected {
					expectedFound = true
				}
				pluginKeys = append(pluginKeys, candidate.Plugin.Meta.Key)
				for _, channelType := range candidate.Plugin.Meta.ChannelTypes {
					if channelType == 0 || channelType == constant.ChannelTypeTaskPlugin {
						continue
					}
					if _, duplicate := seen[channelType]; duplicate {
						continue
					}
					if plugin, indexed := pinned.Generation.GetByChannelType(channelType); indexed && plugin == candidate.Plugin {
						seen[channelType] = struct{}{}
						channelTypes = append(channelTypes, channelType)
					}
				}
			}
			if expectedFound {
				return channelTypes, pluginKeys
			}
		}
	}
	value, exists := c.Get(jsplugin.ContextKeyPinnedPlugin)
	pinned, ok := value.(jsplugin.PinnedPlugin)
	if !exists || !ok || pinned.Generation == nil || pinned.Plugin == nil || pinned.Plugin.Meta.Key != expected {
		return nil, nil
	}
	channelTypes := make([]int, 0, len(pinned.Plugin.Meta.ChannelTypes))
	for _, channelType := range pinned.Plugin.Meta.ChannelTypes {
		if channelType == 0 || channelType == constant.ChannelTypeTaskPlugin {
			continue
		}
		channelTypes = append(channelTypes, channelType)
	}
	return channelTypes, []string{expected}
}

// ChannelSelectError explains why SelectChannelForRequest found no channel.
// Callers render it for their transport: the HTTP distributor localizes
// MessageID with its own helpers and the Responses WebSocket relay wraps it in
// a NewAPIError. Message is set instead of MessageID when the text is a fixed
// error code that clients match on.
type ChannelSelectError struct {
	StatusCode int
	Code       types.ErrorCode
	MessageID  string
	Params     map[string]any
	Message    string
	// FilterKind and Channel identify a candidate rejected by request filters.
	FilterKind dto.ChannelFilterKind
	Channel    *model.Channel
	// NoAvailableChannel marks the "no channel for this group and model"
	// outcome so the distributor can name the claiming task plugin.
	NoAvailableChannel bool
}

// SelectChannelForRequest resolves the channel for one attempt with the rules
// shared by the HTTP distributor and the Responses WebSocket relay: a pinned
// channel wins, then session affinity (first attempt only), then a random
// eligible channel; every candidate must satisfy the request's channel
// filters. The group the channel was chosen from is returned for auto-group
// callers. The caller still applies SetupContextForSelectedChannel.
func SelectChannelForRequest(c *gin.Context, modelName string, retry *RetryParam) (*model.Channel, string, *ChannelSelectError) {
	constraints := GetChannelConstraints(c)
	if pin, found, overridden := constraints.ResolvedPin(); found {
		for _, lost := range overridden {
			logger.LogWarn(c, common.LogText(
				"channel pin overridden: winning_source=%s winning_channel_id=%d overridden_source=%s overridden_channel_id=%d",
				pin.Source, pin.ChannelId, lost.Source, lost.ChannelId,
			))
		}
		channel, err := model.CacheGetChannel(pin.ChannelId)
		if err != nil {
			return nil, "", pinnedChannelUnavailable(pin, http.StatusBadRequest, i18n.MsgDistributorInvalidChannelId)
		}
		if channel.Status != common.ChannelStatusEnabled {
			return nil, "", pinnedChannelUnavailable(pin, http.StatusForbidden, i18n.MsgDistributorChannelDisabled)
		}
		if ok, kind := model.ChannelSatisfiesFilters(channel, modelName, constraints.Filters); !ok {
			return nil, "", &ChannelSelectError{
				StatusCode: http.StatusBadRequest, Code: types.ErrorCode(kind), MessageID: i18n.MsgDistributorNoAvailableChannel,
				Params:     map[string]any{"Group": common.GetContextKeyString(c, constant.ContextKeyUsingGroup), "Model": modelName},
				FilterKind: kind, Channel: channel,
			}
		}
		selectGroup := retry.TokenGroup
		if selectGroup == "auto" {
			return nil, selectGroup, &ChannelSelectError{
				StatusCode: http.StatusForbidden, Code: types.ErrorCodeAccessDenied, MessageID: i18n.MsgDistributorNoAvailableChannel,
				Params: map[string]any{"Group": retry.TokenGroup, "Model": modelName}, NoAvailableChannel: true,
			}
		}
		if !SelectedBillingGroupAllowed(c, selectGroup, modelName) {
			return nil, selectGroup, &ChannelSelectError{
				StatusCode: http.StatusForbidden, Code: types.ErrorCodeAccessDenied, MessageID: i18n.MsgDistributorNoAvailableChannel,
				Params: map[string]any{"Group": retry.TokenGroup, "Model": modelName}, NoAvailableChannel: true,
			}
		}
		// R7-06: Origin-task pins come from user-controlled draft_task/originTaskIds.
		// Enforce channel-group-model authorization so callers cannot bill under a
		// cheaper group while pinning a high-tier channel.
		if pin.Source == dto.PinSourceOriginTask && selectGroup != "" && !model.IsChannelEnabledForGroupModel(selectGroup, modelName, channel.Id) {
			return nil, selectGroup, &ChannelSelectError{
				StatusCode: http.StatusForbidden, Code: types.ErrorCodeAccessDenied, MessageID: i18n.MsgDistributorNoAvailableChannel,
				Params: map[string]any{"Group": retry.TokenGroup, "Model": modelName}, NoAvailableChannel: true,
			}
		}
		return channel, selectGroup, nil
	}

	usingGroup := retry.TokenGroup
	var channel *model.Channel
	var selectGroup string
	skippedAffinityChannelID := 0
	if retry.GetRetry() == 0 {
		if preferredChannelID, found := GetPreferredChannelByAffinity(c, modelName, usingGroup); found {
			sessionMode := RequestPolicy(c).SessionMode
			affinityCooling := sessionMode != "strict" && IsChannelCoolingDown(preferredChannelID)
			affinityUsable := false
			if !affinityCooling {
				preferred, err := model.CacheGetChannel(preferredChannelID)
				affinitySatisfied := false
				if err == nil && preferred != nil && preferred.Status == common.ChannelStatusEnabled {
					affinitySatisfied, _ = model.ChannelSatisfiesFilters(preferred, modelName, constraints.Filters)
				}
				if affinitySatisfied {
					if usingGroup != "auto" && SelectedBillingGroupAllowed(c, usingGroup, modelName) && model.IsChannelEnabledForGroupModel(usingGroup, modelName, preferred.Id) {
						channel = preferred
						selectGroup = usingGroup
						affinityUsable = true
						MarkChannelAffinityUsed(c, usingGroup, preferred.Id)
					}
				}
			}
			if !affinityUsable {
				skippedAffinityChannelID = preferredChannelID
				if affinityCooling {
					// Proactively fail over to the highest-weight healthy channel
					// when the session's bound channel is cooling down.
					retry.PreferMaxWeight = true
				} else if !ShouldKeepChannelAffinityOnChannelDisabled() {
					ClearCurrentChannelAffinityCache(c)
				}
			}
			if !affinityUsable && sessionMode == "strict" {
				return nil, "", &ChannelSelectError{StatusCode: http.StatusServiceUnavailable, Message: "strict_session_binding_unavailable"}
			}
		}
	}

	if channel == nil {
		var err error
		channel, selectGroup, err = CacheGetRandomSatisfiedChannel(retry)
		if err != nil {
			showGroup := usingGroup
			if usingGroup == "auto" {
				showGroup = fmt.Sprintf("auto(%s)", selectGroup)
			}
			errMsg := err.Error()
			if common.IsInternalInfraError(err) || strings.Contains(strings.ToLower(errMsg), "database") {
				common.SysError(common.LogText("channel select failed for group=%s model=%s: %s", showGroup, modelName, errMsg))
				errMsg = "service temporarily unavailable"
			}
			return nil, selectGroup, &ChannelSelectError{
				StatusCode: http.StatusServiceUnavailable, Code: types.ErrorCodeModelNotFound, MessageID: i18n.MsgDistributorGetChannelFailed,
				Params: map[string]any{"Group": showGroup, "Model": modelName, "Error": errMsg},
			}
		}
		if channel == nil {
			return nil, selectGroup, &ChannelSelectError{
				StatusCode: http.StatusServiceUnavailable, Code: types.ErrorCodeModelNotFound, MessageID: i18n.MsgDistributorNoAvailableChannel,
				Params: map[string]any{"Group": usingGroup, "Model": modelName}, NoAvailableChannel: true,
			}
		}
		if skippedAffinityChannelID > 0 && channel.Id != skippedAffinityChannelID {
			MarkChannelFailoverSwitched(c)
		}
	}
	if ok, kind := model.ChannelSatisfiesFilters(channel, modelName, constraints.Filters); !ok {
		return nil, selectGroup, &ChannelSelectError{
			StatusCode: http.StatusServiceUnavailable, Code: types.ErrorCodeModelNotFound, MessageID: i18n.MsgDistributorNoAvailableChannel,
			Params:     map[string]any{"Group": common.GetContextKeyString(c, constant.ContextKeyUsingGroup), "Model": modelName},
			FilterKind: kind, Channel: channel, NoAvailableChannel: true,
		}
	}
	if !SelectedBillingGroupAllowed(c, selectGroup, modelName) {
		return nil, selectGroup, &ChannelSelectError{
			StatusCode: http.StatusServiceUnavailable, Code: types.ErrorCodeModelNotFound, MessageID: i18n.MsgDistributorNoAvailableChannel,
			Params: map[string]any{"Group": usingGroup, "Model": modelName}, NoAvailableChannel: true,
		}
	}
	return channel, selectGroup, nil
}

// Origin-task pins report a fixed code so task polling can tell a retired
// channel from a malformed request.
func pinnedChannelUnavailable(pin dto.ChannelPin, statusCode int, messageID string) *ChannelSelectError {
	if pin.Source == dto.PinSourceOriginTask {
		return &ChannelSelectError{StatusCode: http.StatusBadRequest, Code: "origin_task_channel_disabled", Message: "origin_task_channel_disabled"}
	}
	return &ChannelSelectError{StatusCode: statusCode, MessageID: messageID}
}

// AppendUsedChannel records an attempted channel in the request's channel
// trail, which the retry log and the consume log's admin_info both read.
func AppendUsedChannel(c *gin.Context, channelID int) {
	c.Set("use_channel", append(c.GetStringSlice("use_channel"), fmt.Sprintf("%d", channelID)))
}
