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
const ginKeyChannelRetryPlan = "channel_retry_plan"

// MarkChannelFailedForRequest records failed channels for request logs and
// the async submission exclusion set. Synchronous retry rounds use their plan.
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
	Ctx              *gin.Context
	TokenGroup       string
	ModelName        string
	RequestPath      string
	Retry            *int
	UseCostRetryPlan bool
	ProbeOnly        bool
	AffinityUsed     bool
	RetryRounds      int
	channelPlan      *ChannelRetryPlan
	resetNextTry     bool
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

func (p *RetryParam) HasAvailableChannelRetry() bool {
	if p == nil {
		return false
	}
	plan := p.requestChannelPlan()
	return plan != nil && plan.HasNextMatching(p.ModelName, GetChannelConstraints(p.Ctx).Filters)
}

func (p *RetryParam) SkipChannel(channelID int) {
	if p != nil {
		p.requestChannelPlan().SkipChannel(channelID)
	}
}

func (p *RetryParam) PrepareChannelRetryPlan(selectGroup string) error {
	return p.ensureChannelRetryPlan(selectGroup)
}

// RetryAfterChannelSetupFailure applies the shared retry policy to a channel
// that was selected but could not be initialized. Callers select the next
// candidate so they can refresh channel-dependent billing data first.
func RetryAfterChannelSetupFailure(c *gin.Context, channel *model.Channel, apiErr *types.NewAPIError, retry *RetryParam) bool {
	if c == nil || channel == nil || apiErr == nil {
		return false
	}
	if types.IsChannelError(apiErr) {
		MarkChannelFailedForRequest(c, channel.Id)
		RecordChannelFailureCooldown(c, channel.Id, apiErr)
		if retry != nil {
			retry.SkipChannel(channel.Id)
		}
	}
	decision := DecideRelayRetry(c, apiErr, retry != nil && retry.HasAvailableChannelRetry())
	if decision.Action == "retry" && retry != nil {
		MarkChannelFailoverSwitched(c)
	} else if decision.Action == "retry" {
		decision = PolicyDecision{Action: "stop", Reason: "no_alternative_channel", Source: "routing"}
	}
	RecordPolicyFailure(c, channel.Id, apiErr, decision)
	return decision.Action == "retry"
}

func (p *RetryParam) StartChannelRetries(initialFailedChannelID int) {
	if p != nil {
		p.requestChannelPlan().StartRounds(initialFailedChannelID, p.RetryRounds)
	}
}

func (p *RetryParam) requestChannelPlan() *ChannelRetryPlan {
	if p == nil {
		return nil
	}
	if p.channelPlan != nil {
		return p.channelPlan
	}
	if p.Ctx != nil {
		if value, exists := p.Ctx.Get(ginKeyChannelRetryPlan); exists {
			if plan, ok := value.(*ChannelRetryPlan); ok {
				p.channelPlan = plan
			}
		}
	}
	return p.channelPlan
}

// CacheGetRandomSatisfiedChannel selects by the request's frozen cost order when
// transparent synchronous failover is enabled. Other callers keep their existing
// per-attempt retry contract while still using cost ordering.
func CacheGetRandomSatisfiedChannel(param *RetryParam) (*model.Channel, string, error) {
	selectGroup := param.TokenGroup
	if param.TokenGroup == "auto" {
		return nil, selectGroup, errors.New("auto group has been retired; select a specific group")
	}
	if !SelectedBillingGroupAllowed(param.Ctx, param.TokenGroup, param.ModelName) {
		return nil, param.TokenGroup, nil
	}

	filters := GetChannelConstraints(param.Ctx).Filters
	if param.UseCostRetryPlan {
		plan := param.requestChannelPlan()
		if param.RetryRounds == 1 {
			plan.LimitToFirstRound()
		}
		if param.GetRetry() > 0 {
			if plan == nil || !plan.HasStarted() {
				return nil, selectGroup, nil
			}
			channel, ok := plan.NextChannelMatching(param.ModelName, filters)
			if !ok {
				return nil, selectGroup, nil
			}
			return channel, selectGroup, nil
		}
		if plan != nil && plan.HasStarted() {
			if selected := plan.SelectedChannel(); selected != nil && channelSatisfiesRetryFilters(selected, param.ModelName, filters) {
				return selected, selectGroup, nil
			}
			channel, _ := plan.NextChannelMatching(param.ModelName, filters)
			return channel, selectGroup, nil
		}
		if plan == nil {
			candidates, err := model.SelectSatisfiedChannels(param.TokenGroup, param.ModelName, filters)
			if err != nil {
				return nil, param.TokenGroup, err
			}
			plan = newChannelRetryPlan(candidates)
			param.channelPlan = plan
			if param.Ctx != nil {
				param.Ctx.Set(ginKeyChannelRetryPlan, plan)
			}
		}
		channel := chooseInitialChannel(plan.MatchingCandidates(param.ModelName, filters), GetCoolingChannelIDs())
		if channel != nil {
			plan.StartRounds(channel.Id, param.RetryRounds)
		}
		return channel, selectGroup, nil
	}

	channel, err := model.SelectSatisfiedChannel(param.TokenGroup, param.ModelName, model.ChannelSelectOptions{
		Filters: filters, ExcludeIDs: GetFailedChannelIDsForRequest(param.Ctx), CoolingIDs: GetCoolingChannelIDs(),
	})
	return channel, selectGroup, err
}

func chooseInitialChannel(candidates []*model.Channel, coolingIDs map[int]struct{}) *model.Channel {
	for _, channel := range candidates {
		live, err := model.CacheGetChannel(channel.Id)
		if err != nil || live.Status != common.ChannelStatusEnabled {
			continue
		}
		if _, cooling := coolingIDs[channel.Id]; !cooling {
			return live
		}
	}
	for _, channel := range candidates {
		live, err := model.CacheGetChannel(channel.Id)
		if err == nil && live.Status == common.ChannelStatusEnabled {
			return live
		}
	}
	return nil
}
func (retry *RetryParam) ensureChannelRetryPlan(selectGroup string) error {
	if retry == nil || !retry.UseCostRetryPlan || retry.requestChannelPlan() != nil || retry.Ctx == nil || GetChannelConstraints(retry.Ctx).SuppressesRetry() {
		return nil
	}
	if selectGroup == "" {
		selectGroup = retry.TokenGroup
	}
	candidates, err := model.SelectSatisfiedChannels(selectGroup, retry.ModelName, GetChannelConstraints(retry.Ctx).Filters)
	if err != nil {
		return err
	}
	retry.channelPlan = newChannelRetryPlan(candidates)
	retry.Ctx.Set(ginKeyChannelRetryPlan, retry.channelPlan)
	return nil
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
// channel wins, then session affinity (first attempt only), then source/cost
// order; every candidate must satisfy the request's channel
// filters. The group the channel was chosen from is returned for auto-group
// callers. The caller still applies SetupContextForSelectedChannel.
func SelectChannelForRequest(c *gin.Context, modelName string, retry *RetryParam) (*model.Channel, string, *ChannelSelectError) {
	constraints := GetChannelConstraints(c)
	if retry.UseCostRetryPlan && retry.GetRetry() == 0 {
		retry.channelPlan = nil
		c.Set(ginKeyChannelRetryPlan, (*ChannelRetryPlan)(nil))
	}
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
		if channel.ValidateRoutingConfiguration() != nil {
			return nil, "", pinnedChannelUnavailable(pin, http.StatusServiceUnavailable, i18n.MsgDistributorNoAvailableChannel)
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
			channelEligible := false
			if !affinityCooling {
				preferred, err := model.CacheGetChannel(preferredChannelID)
				if err == nil && preferred != nil && preferred.Status == common.ChannelStatusEnabled && preferred.ValidateRoutingConfiguration() == nil {
					if usingGroup != "auto" && SelectedBillingGroupAllowed(c, usingGroup, modelName) && model.IsChannelEnabledForGroupModel(usingGroup, modelName, preferred.Id) {
						channelEligible = true
						if affinitySatisfied, _ := model.ChannelSatisfiesFilters(preferred, modelName, constraints.Filters); affinitySatisfied {
							channel = preferred
							selectGroup = usingGroup
							affinityUsable = true
							retry.AffinityUsed = true
							if !retry.ProbeOnly {
								MarkChannelAffinityUsed(c, usingGroup, preferred.Id)
							}
						}
					}
				}
			}
			if !affinityUsable {
				skippedAffinityChannelID = preferredChannelID
				// R18-02: Never evict the session affinity cache during a non-strict pre-routing
				// probe or when a healthy channel in the group-model only failed a request-scoped
				// plugin/path filter; evict only when the bound channel itself is unavailable.
				if (!retry.ProbeOnly || sessionMode == "strict") && !affinityCooling && !channelEligible && !ShouldKeepChannelAffinityOnChannelDisabled() {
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
	if err := retry.ensureChannelRetryPlan(selectGroup); err != nil {
		common.SysError(common.LogText("load channel retry order failed for group=%s model=%s: %s", selectGroup, modelName, err.Error()))
		return nil, selectGroup, &ChannelSelectError{StatusCode: http.StatusServiceUnavailable, Code: types.ErrorCodeGetChannelFailed, Message: "channel_routing_unavailable"}
	}
	if retry.UseCostRetryPlan && retry.GetRetry() == 0 {
		retry.StartChannelRetries(channel.Id)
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
