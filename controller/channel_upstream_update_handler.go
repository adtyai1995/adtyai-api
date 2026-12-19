package controller

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func buildFetchModelsHeaders(channel *model.Channel, key string) (http.Header, error) {
	var headers http.Header
	switch channel.Type {
	case constant.ChannelTypeAnthropic:
		headers = GetClaudeAuthHeader(key)
	default:
		headers = GetAuthHeader(key)
	}

	if err := applyFetchModelsHeaderOverrides(channel, key, headers); err != nil {
		return nil, err
	}
	return headers, nil
}

func applyFetchModelsHeaderOverrides(channel *model.Channel, key string, headers http.Header) error {
	info := &relaycommon.RelayInfo{
		IsChannelTest: true,
		ChannelMeta: &relaycommon.ChannelMeta{
			ApiKey:          key,
			HeadersOverride: channel.GetHeaderOverride(),
		},
	}
	overrides, err := relaychannel.ResolveHeaderOverride(info, nil)
	if err != nil {
		return err
	}
	for name, value := range overrides {
		if strings.EqualFold(strings.TrimSpace(name), "Host") {
			return common.NewMessage("Overriding the Host header is not allowed")
		}
		headers.Set(name, value)
	}

	return nil
}

func FetchUpstreamModels(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiErrorT(c, "Invalid channel ID")
		return
	}

	channel, err := model.GetChannelById(id, true)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			common.ApiErrorT(c, "Channel does not exist")
			return
		}
		writeChannelSafeError(c, "failed to get channel", err, "Failed to fetch channel. Please try again later")
		return
	}
	if channelRequiresTaskPluginBind(channel) && !canActWithPermission(c, authz.TaskPluginBind) {
		common.ApiErrorT(c, "Task plugin channels require the task_plugin.bind permission")
		return
	}

	ids, err := fetchChannelUpstreamModelIDs(channel)
	if err != nil {
		writeChannelSafeError(c, "failed to fetch upstream models", err, "Failed to fetch models")
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    ids,
	})
}

type fetchModelsRequest struct {
	ChannelID      int     `json:"channel_id"`
	BaseURL        *string `json:"base_url"`
	Type           int     `json:"type"`
	Key            string  `json:"key"`
	AdvancedCustom *string `json:"advanced_custom"`
	HeaderOverride *string `json:"header_override"`
	Proxy          *string `json:"proxy"`
}

func buildAdvancedCustomModelPreviewChannel(req fetchModelsRequest) (*model.Channel, bool, bool, error) {
	var channel *model.Channel
	usedSavedKey := false
	unsavedTarget := true
	if req.ChannelID > 0 {
		savedChannel, err := model.GetChannelById(req.ChannelID, true)
		if err != nil {
			return nil, false, true, err
		}
		if savedChannel.Type != constant.ChannelTypeAdvancedCustom {
			return nil, false, true, common.NewMessage("Channel type must be advanced custom")
		}
		overrideBaseURL := req.BaseURL != nil && strings.TrimSpace(*req.BaseURL) != strings.TrimSpace(savedChannel.GetBaseURL())
		overrideProxy := req.Proxy != nil && strings.TrimSpace(*req.Proxy) != strings.TrimSpace(savedChannel.GetSetting().Proxy)
		savedHeader := ""
		if savedChannel.HeaderOverride != nil {
			savedHeader = strings.TrimSpace(*savedChannel.HeaderOverride)
		}
		overrideHeader := req.HeaderOverride != nil && strings.TrimSpace(*req.HeaderOverride) != savedHeader
		overrideAdvCustom := false
		if req.AdvancedCustom != nil {
			rawConfig := strings.TrimSpace(*req.AdvancedCustom)
			if rawConfig == "" {
				return nil, false, true, common.NewMessage("advanced_custom is required")
			}
			var incoming dto.AdvancedCustomConfig
			if err := common.UnmarshalJsonStr(rawConfig, &incoming); err != nil {
				return nil, false, true, common.NewMessage("Invalid advanced_custom JSON")
			}
			savedBytes, _ := common.Marshal(normalizeAdvancedCustomForCompare(savedChannel.GetOtherSettings().AdvancedCustom))
			incomingBytes, _ := common.Marshal(normalizeAdvancedCustomForCompare(&incoming))
			overrideAdvCustom = string(savedBytes) != string(incomingBytes)
		}
		savedAdvCustom := savedChannel.GetOtherSettings().AdvancedCustom
		savedProxy := strings.TrimSpace(savedChannel.GetSetting().Proxy)
		channel = savedChannel
		if overrideBaseURL || overrideProxy || overrideHeader || overrideAdvCustom {
			// Never send persisted upstream credentials (key, sensitive headers,
			// route literal auth, proxy credentials, or TLS skip-verify) to
			// caller-overridden endpoints, proxies, headers, or custom configs (R12-001).
			// B-07: Only require an explicit key when the saved channel actually holds one.
			explicitKey := strings.TrimSpace(req.Key)
			if explicitKey == "" && strings.TrimSpace(savedChannel.Key) != "" {
				return nil, false, true, common.NewMessage("Provide an explicit API key when overriding channel endpoint, proxy, headers, or custom config")
			}
			if req.AdvancedCustom == nil && advancedCustomHasSavedLiteralAuth(savedAdvCustom) {
				return nil, false, true, common.NewMessage("Provide an explicit advanced_custom config when overriding channel endpoint, proxy, or headers")
			}
			if explicitKey != "" {
				channel.Key = strings.Split(explicitKey, "\n")[0]
			} else {
				channel.Key = ""
			}
			channel.ChannelInfo.IsMultiKey = false
			channel.ChannelInfo.MultiKeyStatusList = nil
			if req.HeaderOverride == nil {
				channel.HeaderOverride = nil
			}
			channel.ParamOverride = nil
			previewSetting := channel.GetSetting()
			if req.Proxy == nil {
				previewSetting.Proxy = ""
			}
			previewSetting.TLSInsecureSkipVerify = false
			channel.SetSetting(previewSetting)
			unsavedTarget = true
		} else {
			explicitKey := strings.TrimSpace(req.Key)
			if explicitKey != "" {
				channel.Key = strings.Split(explicitKey, "\n")[0]
				channel.ChannelInfo.IsMultiKey = false
				channel.ChannelInfo.MultiKeyStatusList = nil
				usedSavedKey = headerOverrideHasSavedLiteralSecret(savedHeader) ||
					advancedCustomHasSavedLiteralAuth(savedAdvCustom) ||
					proxyHasSavedCredentials(savedProxy)
			} else {
				usedSavedKey = strings.TrimSpace(channel.Key) != "" ||
					headerOverrideHasSavedLiteralSecret(savedHeader) ||
					advancedCustomHasSavedLiteralAuth(savedAdvCustom) ||
					proxyHasSavedCredentials(savedProxy)
			}
			unsavedTarget = false
		}
	} else {
		key := strings.TrimSpace(req.Key)
		if key != "" {
			key = strings.Split(key, "\n")[0]
		}
		channel = &model.Channel{
			Type: req.Type,
			Key:  key,
		}
	}

	if channel.Type != constant.ChannelTypeAdvancedCustom {
		return nil, false, true, common.NewMessage("Channel type must be advanced custom")
	}
	if req.BaseURL != nil {
		baseURL := strings.TrimSpace(*req.BaseURL)
		channel.BaseURL = &baseURL
	}

	settings := channel.GetOtherSettings()
	if req.AdvancedCustom != nil {
		rawConfig := strings.TrimSpace(*req.AdvancedCustom)
		if rawConfig == "" {
			return nil, false, true, common.NewMessage("advanced_custom is required")
		}
		var config dto.AdvancedCustomConfig
		if err := common.UnmarshalJsonStr(rawConfig, &config); err != nil {
			return nil, false, true, common.NewMessage("Invalid advanced_custom JSON")
		}
		settings.AdvancedCustom = &config
	} else if req.ChannelID <= 0 {
		return nil, false, true, common.NewMessage("advanced_custom is required")
	}
	channel.SetOtherSettings(settings)

	if err := applyFetchModelsPreviewTransport(channel, req.HeaderOverride, req.Proxy); err != nil {
		return nil, false, true, err
	}

	if err := channel.ValidateParamOverride(); err != nil {
		return nil, false, true, err
	}
	if err := channel.ValidateSettings(); err != nil {
		return nil, false, true, common.NewMessage("Invalid channel settings format: {{error}}", map[string]any{"error": err.Error()})
	}
	return channel, usedSavedKey, unsavedTarget, nil
}

// normalizeAdvancedCustomForCompare normalizes empty/whitespace converters to
// "none" (matching dto.AdvancedCustomConfig.Validate) so unchanged saved configs
// do not falsely trigger overrideAdvCustom when comparing against form drafts.
func normalizeAdvancedCustomForCompare(cfg *dto.AdvancedCustomConfig) *dto.AdvancedCustomConfig {
	if cfg == nil {
		return nil
	}
	normalized := *cfg
	if len(cfg.Routes) > 0 {
		normalized.Routes = make([]dto.AdvancedCustomRoute, len(cfg.Routes))
		copy(normalized.Routes, cfg.Routes)
		for i := range normalized.Routes {
			conv := strings.TrimSpace(normalized.Routes[i].Converter)
			if conv == "" {
				conv = "none"
			}
			normalized.Routes[i].Converter = conv
		}
	}
	return &normalized
}

func headerOverrideHasSavedLiteralSecret(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	var obj map[string]any
	if err := common.UnmarshalJsonStr(trimmed, &obj); err != nil || obj == nil {
		return true
	}
	for k, v := range obj {
		if !isSensitiveChannelHeaderName(k) || v == nil {
			continue
		}
		strVal, isStr := v.(string)
		if !isStr {
			return true
		}
		if !isSafeHeaderTemplateValue(strings.TrimSpace(strVal)) {
			return true
		}
	}
	return false
}

func advancedCustomHasSavedLiteralAuth(cfg *dto.AdvancedCustomConfig) bool {
	if cfg == nil {
		return false
	}
	for _, route := range cfg.Routes {
		if route.Auth == nil || strings.EqualFold(strings.TrimSpace(route.Auth.Type), dto.AdvancedCustomAuthTypeNone) {
			continue
		}
		val := strings.TrimSpace(route.Auth.Value)
		if val != "" && !isSafeAdvancedCustomAuthValue(val) {
			return true
		}
	}
	return false
}

func proxyHasSavedCredentials(proxy string) bool {
	trimmed := strings.TrimSpace(proxy)
	if trimmed == "" {
		return false
	}
	return sanitizeProxyURLForRead(trimmed) != trimmed
}

// applyFetchModelsPreviewTransport copies the preview request's proxy and header
// override onto the channel that will call the upstream. Ordinary channels and
// advanced-custom previews both use it, so a new channel is not fetched directly
// from this machine when the form already has a proxy.
func applyFetchModelsPreviewTransport(channel *model.Channel, headerOverride *string, proxy *string) error {
	if headerOverride != nil {
		rawHeaderOverride := strings.TrimSpace(*headerOverride)
		if rawHeaderOverride != "" {
			var parsed map[string]any
			if err := common.UnmarshalJsonStr(rawHeaderOverride, &parsed); err != nil {
				return common.NewMessage("header_override must be a JSON object")
			}
			for key := range parsed {
				if strings.EqualFold(strings.TrimSpace(key), "Host") {
					return common.NewMessage("Overriding the Host header is not allowed")
				}
			}
		}
		channel.HeaderOverride = &rawHeaderOverride
	}
	if proxy != nil {
		channelSettings := channel.GetSetting()
		channelSettings.Proxy = strings.TrimSpace(*proxy)
		channel.SetSetting(channelSettings)
	}
	return nil
}

func FetchModels(c *gin.Context) {
	var req fetchModelsRequest

	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid request"))
		return
	}

	var channel *model.Channel
	usedSavedKey := false
	unsavedTarget := true
	if req.Type == constant.ChannelTypeAdvancedCustom || req.ChannelID > 0 {
		var err error
		channel, usedSavedKey, unsavedTarget, err = buildAdvancedCustomModelPreviewChannel(req)
		if err != nil {
			common.ApiError(c, err)
			return
		}
	} else {
		baseURL := ""
		if req.BaseURL != nil {
			baseURL = strings.TrimSpace(*req.BaseURL)
		}
		if baseURL == "" {
			baseURL = constant.GetChannelBaseURL(req.Type)
		}

		key := strings.TrimSpace(req.Key)
		if req.Type != constant.ChannelTypeCodex {
			key = strings.Split(key, "\n")[0]
		}
		channel = &model.Channel{
			Type:    req.Type,
			Key:     key,
			BaseURL: &baseURL,
		}
		if err := applyFetchModelsPreviewTransport(channel, req.HeaderOverride, req.Proxy); err != nil {
			common.ApiError(c, err)
			return
		}
	}
	if usedSavedKey {
		if !recordManageAudit(c, "channel.fetch_models_saved", map[string]any{"channel_id": req.ChannelID}) {
			common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Audit log unavailable; operation aborted"))
			return
		}
	}

	models, err := fetchChannelUpstreamModelIDsWithOptions(channel, unsavedTarget)
	if err != nil {
		common.ApiErrorT(c, "Failed to fetch models: {{error}}", map[string]any{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    models,
	})
}

func ApplyChannelUpstreamModelUpdates(c *gin.Context) {
	var req applyChannelUpstreamModelUpdatesRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if req.ID <= 0 {
		common.ApiErrorT(c, "Invalid channel ID")
		return
	}

	channel, err := model.GetChannelById(req.ID, true)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	hasTaskPluginBind := canActWithPermission(c, authz.TaskPluginBind)
	if channelRequiresTaskPluginBind(channel) && !hasTaskPluginBind {
		common.ApiErrorT(c, "Task plugin channels require the task_plugin.bind permission")
		return
	}
	beforeSettings := channel.GetOtherSettings()
	ignoredModels := intersectModelNames(req.IgnoreModels, beforeSettings.UpstreamModelUpdateLastDetectedModels)

	addedModels, removedModels, remainingModels, remainingRemoveModels, modelsChanged, err := applyChannelUpstreamModelUpdates(
		channel,
		req.AddModels,
		req.IgnoreModels,
		req.RemoveModels,
		hasTaskPluginBind,
	)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	if modelsChanged {
		refreshChannelRuntimeCache()
	}

	sanitizedSettings := channel.OtherSettings
	sanitizeChannelOtherSettingsForRead(&sanitizedSettings)
	recordManageAudit(c, "channel.upstream_apply", map[string]any{
		"id": channel.Id,
	})
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"id":                      channel.Id,
			"added_models":            addedModels,
			"removed_models":          removedModels,
			"ignored_models":          ignoredModels,
			"remaining_models":        remainingModels,
			"remaining_remove_models": remainingRemoveModels,
			"models":                  channel.Models,
			"settings":                sanitizedSettings,
		},
	})
}

func DetectChannelUpstreamModelUpdates(c *gin.Context) {
	var req applyChannelUpstreamModelUpdatesRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if req.ID <= 0 {
		common.ApiErrorT(c, "Invalid channel ID")
		return
	}

	channel, err := model.GetChannelById(req.ID, true)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			common.ApiErrorT(c, "Channel not found")
			return
		}
		common.ApiError(c, err)
		return
	}
	if channelRequiresTaskPluginBind(channel) && !canActWithPermission(c, authz.TaskPluginBind) {
		common.ApiErrorT(c, "Task plugin channels require the task_plugin.bind permission")
		return
	}

	settings := channel.GetOtherSettings()
	modelsChanged, autoAdded, err := checkAndPersistChannelUpstreamModelUpdates(channel, &settings, true, false)
	if err != nil {
		var msg *common.Message
		if errors.As(err, &msg) {
			common.ApiError(c, err)
			return
		}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			common.ApiErrorT(c, "Channel not found")
			return
		}
		common.SysError(common.LogText("failed to detect upstream model updates: channel_id=%d error=%s", channel.Id, err.Error()))
		if errors.Is(err, errUpstreamModelUpdatePersistence) {
			common.ApiError(c, common.NewMessage("Operation failed"))
			return
		}
		maskedErr := common.MaskSensitiveInfo(err.Error(), channel.GetBaseURL(), channel.GetSetting().Proxy)
		common.ApiError(c, maskedUpstreamUpdateError{msg: maskedErr, err: err})
		return
	}
	if modelsChanged {
		refreshChannelRuntimeCache()
	}
	recordManageAudit(c, "channel.upstream_detect", map[string]any{
		"id":             channel.Id,
		"models_changed": modelsChanged,
		"auto_added":     autoAdded,
	})

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": detectChannelUpstreamModelUpdatesResult{
			ChannelID:       channel.Id,
			ChannelName:     channel.Name,
			AddModels:       normalizeModelNames(settings.UpstreamModelUpdateLastDetectedModels),
			RemoveModels:    normalizeModelNames(settings.UpstreamModelUpdateLastRemovedModels),
			LastCheckTime:   settings.UpstreamModelUpdateLastCheckTime,
			AutoAddedModels: autoAdded,
		},
	})
}

func applyChannelUpstreamModelUpdates(
	channel *model.Channel,
	addModelsInput []string,
	ignoreModelsInput []string,
	removeModelsInput []string,
	hasTaskPluginBind bool,
) (
	addedModels []string,
	removedModels []string,
	remainingModels []string,
	remainingRemoveModels []string,
	modelsChanged bool,
	err error,
) {
	var addModels, removeModels []string
	if err := model.DB.Transaction(func(tx *gorm.DB) error {
		// R7-19: Lock and reload the authoritative channel row inside the transaction
		// so concurrent disable/delete/group updates cannot be overwritten by stale snapshots.
		var locked model.Channel
		if err := model.AdtyLockForUpdate(tx).First(&locked, "id = ?", channel.Id).Error; err != nil {
			return err
		}
		if channelRequiresTaskPluginBind(&locked) && !hasTaskPluginBind {
			return common.NewMessage("Task plugin channels require the task_plugin.bind permission")
		}
		settings := locked.GetOtherSettings()
		pendingAddModels := normalizeModelNames(settings.UpstreamModelUpdateLastDetectedModels)
		pendingRemoveModels := normalizeModelNames(settings.UpstreamModelUpdateLastRemovedModels)
		addModels = intersectModelNames(addModelsInput, pendingAddModels)
		ignoreModels := intersectModelNames(ignoreModelsInput, pendingAddModels)
		removeModels = intersectModelNames(removeModelsInput, pendingRemoveModels)
		removeModels = subtractModelNames(removeModels, addModels)

		originModels := normalizeModelNames(locked.GetModels())
		nextModels := applySelectedModelChanges(originModels, addModels, removeModels)
		modelsChanged = !slices.Equal(originModels, nextModels)
		if modelsChanged {
			locked.Models = strings.Join(nextModels, ",")
		}

		settings.UpstreamModelUpdateIgnoredModels = mergeModelNames(settings.UpstreamModelUpdateIgnoredModels, ignoreModels)
		if len(addModels) > 0 {
			settings.UpstreamModelUpdateIgnoredModels = subtractModelNames(settings.UpstreamModelUpdateIgnoredModels, addModels)
		}
		remainingModels = subtractModelNames(pendingAddModels, append(addModels, ignoreModels...))
		remainingRemoveModels = subtractModelNames(pendingRemoveModels, removeModels)
		settings.UpstreamModelUpdateLastDetectedModels = remainingModels
		settings.UpstreamModelUpdateLastRemovedModels = remainingRemoveModels
		settings.UpstreamModelUpdateLastCheckTime = common.GetTimestamp()

		if err := updateChannelUpstreamModelSettings(tx, &locked, settings, modelsChanged); err != nil {
			return err
		}
		channel.Models = locked.Models
		channel.OtherSettings = locked.OtherSettings
		if !modelsChanged {
			return nil
		}
		return locked.UpdateAbilities(tx)
	}); err != nil {
		return nil, nil, nil, nil, false, err
	}
	return addModels, removeModels, remainingModels, remainingRemoveModels, modelsChanged, nil
}

func collectPendingApplyUpstreamModelChanges(settings dto.ChannelOtherSettings) (pendingAddModels []string, pendingRemoveModels []string) {
	return normalizeModelNames(settings.UpstreamModelUpdateLastDetectedModels), normalizeModelNames(settings.UpstreamModelUpdateLastRemovedModels)
}

func findEnabledChannelsAfterID(lastID int, batchSize int) ([]*model.Channel, error) {
	var channels []*model.Channel
	query := model.DB.
		Select(channelUpstreamModelUpdateSelectFields).
		Where("status = ?", common.ChannelStatusEnabled).
		Order("id asc").
		Limit(batchSize)
	if lastID > 0 {
		query = query.Where("id > ?", lastID)
	}
	return channels, query.Find(&channels).Error
}

func ApplyAllChannelUpstreamModelUpdates(c *gin.Context) {
	results := make([]applyAllChannelUpstreamModelUpdatesResult, 0)
	failed := make([]int, 0)
	refreshNeeded := false
	defer func() {
		if refreshNeeded {
			refreshChannelRuntimeCache()
		}
	}()
	addedModelCount := 0
	removedModelCount := 0
	hasTaskPluginBind := canActWithPermission(c, authz.TaskPluginBind)

	lastID := 0
	for {
		channels, err := findEnabledChannelsAfterID(lastID, channelUpstreamModelUpdateTaskBatchSize)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		if len(channels) == 0 {
			break
		}
		lastID = channels[len(channels)-1].Id

		for _, channel := range channels {
			if channel == nil {
				continue
			}
			if channelRequiresTaskPluginBind(channel) && !hasTaskPluginBind {
				continue
			}

			settings := channel.GetOtherSettings()
			if !settings.UpstreamModelUpdateCheckEnabled {
				continue
			}

			pendingAddModels, pendingRemoveModels := collectPendingApplyUpstreamModelChanges(settings)
			if len(pendingAddModels) == 0 && len(pendingRemoveModels) == 0 {
				continue
			}

			addedModels, removedModels, remainingModels, remainingRemoveModels, modelsChanged, err := applyChannelUpstreamModelUpdates(
				channel,
				pendingAddModels,
				nil,
				pendingRemoveModels,
				hasTaskPluginBind,
			)
			if err != nil {
				failed = append(failed, channel.Id)
				continue
			}
			if modelsChanged {
				refreshNeeded = true
			}
			addedModelCount += len(addedModels)
			removedModelCount += len(removedModels)
			results = append(results, applyAllChannelUpstreamModelUpdatesResult{
				ChannelID:             channel.Id,
				ChannelName:           channel.Name,
				AddedModels:           addedModels,
				RemovedModels:         removedModels,
				RemainingModels:       remainingModels,
				RemainingRemoveModels: remainingRemoveModels,
			})
		}

		if len(channels) < channelUpstreamModelUpdateTaskBatchSize {
			break
		}
	}

	recordManageAudit(c, "channel.upstream_apply_all", map[string]any{
		"count": len(results),
	})
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"processed_channels": len(results),
			"added_models":       addedModelCount,
			"removed_models":     removedModelCount,
			"failed_channel_ids": failed,
			"results":            results,
		},
	})
}

// DetectAllChannelUpstreamModelUpdates enqueues a model_update system task
// (manual variant) instead of scanning inline. Routing the manual trigger
// through the framework gives it the same cross-instance lease dedup and run
// history as the scheduled scan. If any model_update task is already active, the
// manual run is rejected so the caller does not mistake a scheduled run for this
// manual one.
func DetectAllChannelUpstreamModelUpdates(c *gin.Context) {
	task, created, err := service.EnqueueSystemTask(model.SystemTaskTypeModelUpdate, modelUpdateTaskPayload{
		Manual:                 true,
		SkipTaskPluginChannels: !canActWithPermission(c, authz.TaskPluginBind),
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if !created {
		msg := common.NewMessage("A model update task is already running or queued. Cannot start this manual task")
		common.ApiErrorStatus(c, http.StatusConflict, msg, gin.H{"data": gin.H{
			"task_id": task.TaskID,
			"status":  task.Status,
			"type":    task.Type,
		}})
		return
	}

	recordManageAudit(c, "channel.upstream_detect_all", map[string]any{
		"task_id": task.TaskID,
	})
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"task_id": task.TaskID,
			"status":  task.Status,
		},
	})
}
