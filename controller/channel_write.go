package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
)

func RefreshCodexChannelCredential(c *gin.Context) {
	channelId, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiErrorT(c, "Invalid channel ID")
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()

	oauthKey, ch, err := service.RefreshCodexChannelCredential(ctx, channelId, service.CodexCredentialRefreshOptions{ResetCaches: true})
	if err != nil {
		common.SysError(common.LogText("failed to refresh codex channel credential: %s", err.Error()))
		common.ApiErrorT(c, "Failed to refresh credentials. Please try again later")
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success":     true,
		"message":     "Credentials refreshed",
		"message_key": "Credentials refreshed",
		"data": gin.H{
			"expires_at":   oauthKey.Expired,
			"last_refresh": oauthKey.LastRefresh,
			"account_id":   oauthKey.AccountID,
			"email":        oauthKey.Email,
			"channel_id":   ch.Id,
			"channel_type": ch.Type,
			"channel_name": ch.Name,
		},
	})
}

type AddChannelRequest struct {
	Mode                      string                `json:"mode"`
	MultiKeyMode              constant.MultiKeyMode `json:"multi_key_mode"`
	BatchAddSetKeyPrefix2Name bool                  `json:"batch_add_set_key_prefix_2_name"`
	Channel                   *model.Channel        `json:"channel"`
}

func getVertexArrayKeys(keys string) ([]string, error) {
	if keys == "" {
		return nil, nil
	}
	var keyArray []any
	err := common.Unmarshal([]byte(keys), &keyArray)
	if err != nil {
		return nil, common.NewMessage("Batch-adding Vertex AI keys requires a JSON array, for example {{example}}. Check the input: {{error}}", map[string]any{"example": "[{key1}, {key2}...]", "error": err.Error()})
	}
	cleanKeys := make([]string, 0, len(keyArray))
	for _, key := range keyArray {
		var keyStr string
		switch v := key.(type) {
		case string:
			keyStr = strings.TrimSpace(v)
		default:
			bytes, err := common.Marshal(v)
			if err != nil {
				return nil, common.NewMessage("Failed to encode Vertex AI key JSON: {{error}}", map[string]any{"error": err.Error()})
			}
			keyStr = string(bytes)
		}
		if keyStr != "" {
			cleanKeys = append(cleanKeys, keyStr)
		}
	}
	if len(cleanKeys) == 0 {
		return nil, common.NewMessage("Vertex AI keys for batch adding cannot be empty")
	}
	return cleanKeys, nil
}

func AddChannel(c *gin.Context) {
	addChannelRequest := AddChannelRequest{}
	err := c.ShouldBindJSON(&addChannelRequest)
	if err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}

	if addChannelRequest.Channel == nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	// Sanitize server-managed/read-only fields and allowlist initial status on creation (P1-15).
	addChannelRequest.Channel.Id = 0
	addChannelRequest.Channel.UsedQuota = 0
	addChannelRequest.Channel.Balance = 0
	addChannelRequest.Channel.BalanceUpdatedTime = 0
	addChannelRequest.Channel.TestTime = 0
	addChannelRequest.Channel.ResponseTime = 0
	if addChannelRequest.Channel.Status != 0 && !isManageableChannelStatus(addChannelRequest.Channel.Status) {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	// Binding a plugin needs the same permission on a New API channel as the
	// type-61 channel dedicated to it.
	if (addChannelRequest.Channel.Type == constant.ChannelTypeTaskPlugin || len(addChannelRequest.Channel.GetSetting().TaskPluginBindings()) > 0) &&
		!canActWithPermission(c, authz.TaskPluginBind) {
		common.ApiErrorT(c, "Task plugin channels require the task_plugin.bind permission")
		return
	}

	baseURLFromPluginDefault := addChannelRequest.Channel != nil &&
		addChannelRequest.Channel.Type == constant.ChannelTypeTaskPlugin &&
		(addChannelRequest.Channel.BaseURL == nil || strings.TrimSpace(*addChannelRequest.Channel.BaseURL) == "")
	// 使用统一的校验函数
	if err := validateChannel(addChannelRequest.Channel, true); err != nil {
		common.ApiError(c, err)
		return
	}

	addChannelRequest.Channel.CreatedTime = common.GetTimestamp()
	keys := make([]string, 0)
	switch addChannelRequest.Mode {
	case "multi_to_single":
		addChannelRequest.Channel.ChannelInfo.IsMultiKey = true
		addChannelRequest.Channel.ChannelInfo.MultiKeyMode = addChannelRequest.MultiKeyMode
		if addChannelRequest.Channel.Type == constant.ChannelTypeVertexAi && addChannelRequest.Channel.GetOtherSettings().VertexKeyType != dto.VertexKeyTypeAPIKey {
			array, err := getVertexArrayKeys(addChannelRequest.Channel.Key)
			if err != nil {
				common.ApiError(c, err)
				return
			}
			addChannelRequest.Channel.ChannelInfo.MultiKeySize = len(array)
			addChannelRequest.Channel.Key = strings.Join(array, "\n")
		} else {
			cleanKeys := make([]string, 0)
			for key := range strings.SplitSeq(addChannelRequest.Channel.Key, "\n") {
				key = strings.TrimSpace(key)
				if key == "" {
					continue
				}
				cleanKeys = append(cleanKeys, key)
			}
			if len(cleanKeys) == 0 {
				common.ApiErrorT(c, "Batch adding requires at least one key")
				return
			}
			addChannelRequest.Channel.ChannelInfo.MultiKeySize = len(cleanKeys)
			addChannelRequest.Channel.Key = strings.Join(cleanKeys, "\n")
		}
		keys = []string{addChannelRequest.Channel.Key}
	case "batch":
		if addChannelRequest.Channel.Type == constant.ChannelTypeVertexAi && addChannelRequest.Channel.GetOtherSettings().VertexKeyType != dto.VertexKeyTypeAPIKey {
			// multi json
			keys, err = getVertexArrayKeys(addChannelRequest.Channel.Key)
			if err != nil {
				common.ApiError(c, err)
				return
			}
		} else {
			keys = make([]string, 0)
			for _, key := range strings.Split(addChannelRequest.Channel.Key, "\n") {
				key = strings.TrimSpace(key)
				if key == "" {
					continue
				}
				keys = append(keys, key)
			}
		}
	case "single":
		keys = []string{addChannelRequest.Channel.Key}
	default:
		common.ApiErrorT(c, "Unsupported add mode")
		return
	}

	channels := make([]model.Channel, 0, len(keys))
	for _, key := range keys {
		if key == "" {
			continue
		}
		localChannel := *addChannelRequest.Channel
		localChannel.Key = key
		if addChannelRequest.BatchAddSetKeyPrefix2Name && len(keys) > 1 {
			keyPrefix := key
			if len(key) > 8 {
				keyPrefix = key[:8]
			}
			localChannel.Name = fmt.Sprintf("%s %s", addChannelRequest.Channel.Name, keyPrefix)
		}
		channels = append(channels, localChannel)
	}
	if len(channels) == 0 {
		common.ApiErrorT(c, "Batch adding requires at least one key")
		return
	}
	err = model.BatchInsertChannels(channels)
	if err != nil {
		writeChannelMutationError(c, err)
		return
	}
	_ = model.RefreshChannelCache()
	model.InvalidatePricingCache()
	createAudit := map[string]any{
		"name":  addChannelRequest.Channel.Name,
		"type":  addChannelRequest.Channel.Type,
		"count": len(channels),
	}
	if baseURLFromPluginDefault {
		createAudit["base_url_source"] = "plugin_default"
	}
	recordManageAudit(c, "channel.create", createAudit)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
	return
}

func DeleteChannel(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	channelName := ""
	channelProxy := ""
	channelLookupFailed := false
	if existing, err := model.GetChannelById(id, false); err == nil && existing != nil {
		channelName = existing.Name
		channelProxy = existing.GetSetting().Proxy
	} else {
		channelLookupFailed = true
	}
	channel := model.Channel{Id: id}
	err := channel.Delete()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	_ = model.RefreshChannelCache()
	model.InvalidatePricingCache()
	if channelLookupFailed {
		service.ResetProxyClientCache()
	} else {
		service.InvalidateProxyClient(channelProxy)
	}
	recordManageAudit(c, "channel.delete", map[string]any{
		"id":   id,
		"name": channelName,
	})
	closeActiveChannelWebSockets([]int{id})
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
	return
}

type PatchChannel struct {
	model.Channel
	MultiKeyMode *string `json:"multi_key_mode"`
	KeyMode      *string `json:"key_mode"` // 多key模式下密钥覆盖或者追加
}

type ChannelStatusRequest struct {
	Status int `json:"status"`
}

func effectiveChannelTaskPluginBindings(ch *model.Channel) []string {
	if ch == nil {
		return nil
	}
	if ch.Type != constant.ChannelTypeTaskPlugin && ch.Type != constant.ChannelTypeNewAPI {
		return nil
	}
	return ch.GetSetting().TaskPluginBindings()
}

// UpdateChannel applies authorized channel edits and refreshes routing state.
// Replacing all keys clears their old disable state and restores exhausted channels.
func UpdateChannel(c *gin.Context) {
	channel := PatchChannel{}
	rawBody, err := c.GetRawData()
	if err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	var requestData map[string]any
	if err := common.Unmarshal(rawBody, &requestData); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	// R8-03 & R9-02: Require canonical ASCII lowercase snake_case keys before
	// struct decoding so uppercase and Unicode SimpleFold variants (e.g. U+017F)
	// cannot bypass requestData guards.
	for k := range requestData {
		if !isCanonicalASCIILowerKey(k) {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
	}
	if _, ok := requestData["status"]; ok {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err := common.Unmarshal(rawBody, &channel); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if channel.Status != 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if _, ok := requestData["channel_source"]; !ok {
		common.ApiErrorT(c, "Select a valid channel source.")
		return
	}
	if _, ok := requestData["supply_cost_multiplier"]; !ok {
		common.ApiErrorT(c, "Supply cost multiplier is required.")
		return
	}
	if err := channel.ValidateRoutingConfiguration(); err != nil {
		common.ApiError(c, err)
		return
	}
	clearChannelReadOnlyFields(&channel, requestData)

	_, groupProvided := requestData["group"]
	if groupProvided || channel.Group != "" {
		channel.NormalizeGroup()
		groups := channel.GetGroups()
		if len(groups) == 0 {
			common.ApiError(c, model.ErrChannelNoGroup)
			return
		}
		if err := validateChannelGroups(groups); err != nil {
			common.ApiError(c, err)
			return
		}
	}
	// Preserve existing ChannelInfo to ensure multi-key channels keep correct state even if the client does not send ChannelInfo in the request.
	// Hold the polling lock from this read through the write so an automatic
	// key disable cannot commit a newer channel_info and then lose it.
	lock := model.GetChannelPollingLock(channel.Id)
	lock.Lock()
	defer lock.Unlock()
	originChannel, err := model.GetChannelById(channel.Id, true)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	restoreRedactedChannelSecrets(&channel, originChannel, requestData)
	// R9-03: Derive effective channel type from originChannel before enforcing
	// TaskPluginBind and type-specific validation so omitting "type" in partial
	// updates cannot bypass permissions or validations.
	effectiveType := channel.Type
	if effectiveType == 0 {
		effectiveType = originChannel.Type
	}
	if (originChannel.Type == constant.ChannelTypeTaskPlugin || effectiveType == constant.ChannelTypeTaskPlugin) &&
		!canActWithPermission(c, authz.TaskPluginBind) {
		common.ApiErrorT(c, "Task plugin channels require the task_plugin.bind permission")
		return
	}
	_, supplyCostProvided := requestData["supply_cost_multiplier"]
	candidate := *originChannel
	if supplyCostProvided {
		candidate.SupplyCostMultiplier = channel.SupplyCostMultiplier
	}
	candidate.Type = effectiveType
	candidate.ChannelSource = channel.ChannelSource
	candidate.Key = channel.Key
	if _, ok := requestData["base_url"]; ok || channel.BaseURL != nil {
		candidate.BaseURL = channel.BaseURL
	}
	_, otherProvided := requestData["other"]
	if otherProvided {
		candidate.Other = channel.Other
	}
	if _, ok := requestData["setting"]; ok || channel.Setting != nil {
		candidate.Setting = channel.Setting
	}
	if _, ok := requestData["settings"]; ok {
		candidate.OtherSettings = channel.OtherSettings
	}
	_, modelsProvided := requestData["models"]
	if modelsProvided {
		candidate.Models = channel.Models
	}
	if groupProvided || channel.Group != "" {
		candidate.Group = channel.Group
	}
	if _, ok := requestData["model_mapping"]; ok || channel.ModelMapping != nil {
		candidate.ModelMapping = channel.ModelMapping
	}
	if _, ok := requestData["status_code_mapping"]; ok || channel.StatusCodeMapping != nil {
		candidate.StatusCodeMapping = channel.StatusCodeMapping
	}
	if _, ok := requestData["param_override"]; ok || channel.ParamOverride != nil {
		candidate.ParamOverride = channel.ParamOverride
	}
	if _, ok := requestData["header_override"]; ok || channel.HeaderOverride != nil {
		candidate.HeaderOverride = channel.HeaderOverride
	}
	if _, ok := requestData["remark"]; ok || channel.Remark != nil {
		candidate.Remark = channel.Remark
	}
	baseURLFromPluginDefault := effectiveType == constant.ChannelTypeTaskPlugin &&
		(candidate.BaseURL == nil || strings.TrimSpace(*candidate.BaseURL) == "")
	if effectiveType != originChannel.Type && !constant.IsActiveChannelType(effectiveType) {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	// Changing which plugins a channel effectively binds (including activating or
	// deactivating a binding by switching channel type while omitting "setting")
	// requires TaskPluginBind on any channel type; resubmitting an unchanged New API
	// binding list does not, so administrators without it can still edit the rest of a gateway channel.
	if (!slices.Equal(effectiveChannelTaskPluginBindings(&candidate), effectiveChannelTaskPluginBindings(originChannel)) ||
		!slices.Equal(candidate.GetSetting().TaskPluginBindings(), originChannel.GetSetting().TaskPluginBindings())) &&
		!canActWithPermission(c, authz.TaskPluginBind) {
		common.ApiErrorT(c, "Task plugin channels require the task_plugin.bind permission")
		return
	}
	if err := validateChannel(&candidate, false); err != nil {
		common.ApiError(c, err)
		return
	}
	if baseURLFromPluginDefault && candidate.BaseURL != nil {
		channel.BaseURL = candidate.BaseURL
	}
	originProxy := originChannel.GetSetting().Proxy
	proxyChanged := false
	_, settingProvided := requestData["setting"]
	settingPresent := settingProvided || channel.Setting != nil
	if settingPresent {
		newProxy, _ := service.NormalizeProxyURL(channel.GetSetting().Proxy)
		normalizedOriginProxy, originProxyErr := service.NormalizeProxyURL(originProxy)
		proxyChanged = originProxyErr != nil || normalizedOriginProxy != newProxy
	}

	// Always copy the original ChannelInfo so that fields like IsMultiKey and MultiKeySize are retained.
	channel.ChannelInfo = originChannel.ChannelInfo

	if channelHasSensitiveChanges(&channel, originChannel, requestData) &&
		!canActWithPermission(c, authz.ChannelSensitiveWrite) {
		common.ApiErrorT(c, "Unauthorized, insufficient privileges")
		return
	}

	// If the request explicitly specifies a new MultiKeyMode, apply it on top of the original info.
	if channel.MultiKeyMode != nil && *channel.MultiKeyMode != "" {
		channel.ChannelInfo.MultiKeyMode = constant.MultiKeyMode(*channel.MultiKeyMode)
	}

	// 处理多key模式下的密钥追加/覆盖逻辑
	if channel.KeyMode != nil && channel.ChannelInfo.IsMultiKey {
		switch *channel.KeyMode {
		case "append":
			// 追加模式：将新密钥添加到现有密钥列表
			if originChannel.Key != "" {
				var newKeys []string
				var existingKeys []string

				// 解析现有密钥
				if strings.HasPrefix(strings.TrimSpace(originChannel.Key), "[") {
					// JSON数组格式
					var arr []json.RawMessage
					if err := common.Unmarshal([]byte(strings.TrimSpace(originChannel.Key)), &arr); err == nil {
						existingKeys = make([]string, len(arr))
						for i, v := range arr {
							existingKeys[i] = string(v)
						}
					}
				} else {
					// 换行分隔格式
					existingKeys = strings.Split(strings.Trim(originChannel.Key, "\n"), "\n")
				}

				// 处理 Vertex AI 的特殊情况
				if effectiveType == constant.ChannelTypeVertexAi && candidate.GetOtherSettings().VertexKeyType != dto.VertexKeyTypeAPIKey {
					trimmedKey := strings.TrimSpace(channel.Key)
					if trimmedKey != "" {
						// 尝试解析新密钥为JSON数组或单个JSON对象并压缩为单行
						if strings.HasPrefix(trimmedKey, "[") {
							array, err := getVertexArrayKeys(trimmedKey)
							if err != nil {
								common.ApiErrorT(c, "Failed to parse appended keys: {{error}}", map[string]any{"error": err.Error()})
								return
							}
							newKeys = array
						} else {
							var keyObj map[string]any
							if err := common.Unmarshal([]byte(trimmedKey), &keyObj); err != nil || keyObj == nil {
								common.ApiErrorT(c, "Vertex AI service account key must be valid JSON")
								return
							}
							compacted, err := common.Marshal(keyObj)
							if err != nil {
								common.ApiErrorT(c, "Vertex AI service account key must be valid JSON")
								return
							}
							newKeys = []string{string(compacted)}
						}
					}
				} else {
					// 普通渠道的处理
					inputKeys := strings.SplitSeq(channel.Key, "\n")
					for key := range inputKeys {
						key = strings.TrimSpace(key)
						if key != "" {
							newKeys = append(newKeys, key)
						}
					}
				}

				seen := make(map[string]struct{}, len(existingKeys)+len(newKeys))
				for _, key := range existingKeys {
					normalized := strings.TrimSpace(key)
					if normalized == "" {
						continue
					}
					seen[normalized] = struct{}{}
				}
				dedupedNewKeys := make([]string, 0, len(newKeys))
				for _, key := range newKeys {
					normalized := strings.TrimSpace(key)
					if normalized == "" {
						continue
					}
					if _, ok := seen[normalized]; ok {
						continue
					}
					seen[normalized] = struct{}{}
					dedupedNewKeys = append(dedupedNewKeys, normalized)
				}

				allKeys := append(existingKeys, dedupedNewKeys...)
				channel.Key = strings.Join(allKeys, "\n")
			}
		case "replace":
			// Disabled state belongs to the old keys, not their replacement indexes.
			// An empty or whitespace-only key leaves the stored keys unchanged.
			if strings.TrimSpace(channel.Key) == "" {
				channel.Key = ""
			} else if effectiveType == constant.ChannelTypeVertexAi && candidate.GetOtherSettings().VertexKeyType != dto.VertexKeyTypeAPIKey {
				array, err := getVertexArrayKeys(channel.Key)
				if err != nil {
					common.ApiError(c, err)
					return
				}
				channel.Key = strings.Join(array, "\n")
			} else {
				cleanKeys := make([]string, 0)
				for key := range strings.SplitSeq(channel.Key, "\n") {
					key = strings.TrimSpace(key)
					if key == "" {
						continue
					}
					cleanKeys = append(cleanKeys, key)
				}
				channel.Key = strings.Join(cleanKeys, "\n")
			}
			if channel.Key != "" {
				channel.ChannelInfo.MultiKeyStatusList = nil
				channel.ChannelInfo.MultiKeyDisabledReason = nil
				channel.ChannelInfo.MultiKeyDisabledTime = nil
				info := originChannel.GetOtherInfo()
				if (originChannel.Status == common.ChannelStatusManuallyDisabled || originChannel.Status == common.ChannelStatusAutoDisabled) &&
					info["status_reason"] == model.ChannelStatusReasonAllKeysDisabled &&
					hasEnabledMultiKey(&channel.Channel) &&
					(len(channel.GetGroups()) > 0 || (channel.Group == "" && len(originChannel.GetGroups()) > 0)) {
					channel.Status = common.ChannelStatusEnabled
					maps.Copy(info, channel.GetOtherInfo())
					info["status_reason"] = ""
					info["status_time"] = common.GetTimestamp()
					channel.SetOtherInfo(info)
				}
			}
		}
	}
	if (groupProvided || channel.Group != "") && channelGroupsEqual(channel.GetGroups(), originChannel.GetGroups()) {
		// Preserve unchanged legacy groups when editing non-group channel fields;
		// channel.Update reloads the stored group column and skips re-validating it.
		channel.Group = ""
	}
	clearModels := modelsProvided && channel.Models == ""
	clearOther := otherProvided && channel.Other == ""
	err = channel.UpdateWithClearFlags(clearModels, clearOther, supplyCostProvided && channel.SupplyCostMultiplier == nil)
	if err != nil {
		writeChannelMutationError(c, err)
		return
	}
	_ = model.RefreshChannelCache()
	model.InvalidatePricingCache()
	if proxyChanged {
		service.InvalidateProxyClient(originProxy)
	}
	// 记录变更的字段名（语言无关的字段标识），密钥仅记录"已更换"绝不记录内容。
	changedFields := make([]string, 0)
	if channel.ChannelSource != originChannel.ChannelSource {
		changedFields = append(changedFields, "channel_source")
	}
	if supplyCostProvided && !equalChannelValue(channel.SupplyCostMultiplier, originChannel.SupplyCostMultiplier) {
		changedFields = append(changedFields, "supply_cost_multiplier")
	}
	if channel.Models != originChannel.Models {
		changedFields = append(changedFields, "models")
	}
	if channel.Group != originChannel.Group {
		changedFields = append(changedFields, "group")
	}
	if channel.Type != originChannel.Type {
		changedFields = append(changedFields, "type")
	}
	if !equalChannelValue(channel.BaseURL, originChannel.BaseURL) {
		changedFields = append(changedFields, "base_url")
	}
	if channel.Key != "" && channel.Key != originChannel.Key {
		changedFields = append(changedFields, "key")
	}
	updateAudit := map[string]any{
		"id":             channel.Id,
		"name":           channel.Name,
		"changed_fields": changedFields,
	}
	if baseURLFromPluginDefault {
		updateAudit["base_url_source"] = "plugin_default"
	}
	recordManageAudit(c, "channel.update", updateAudit)
	channel.Key = ""
	sanitizeChannelForRead(&channel.Channel)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    channel,
	})
	return
}

func UpdateChannelStatus(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	req := ChannelStatusRequest{}
	if err := c.ShouldBindJSON(&req); err != nil || !isManageableChannelStatus(req.Status) {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	changed, err := model.UpdateChannelStatusWithError(id, "", req.Status, "manual operation")
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if changed {
		_ = model.RefreshChannelCache()
		model.InvalidatePricingCache()
		if req.Status != common.ChannelStatusEnabled {
			closeActiveChannelWebSockets([]int{id})
		}
	}
	recordManageAudit(c, "channel.status_update", map[string]any{
		"id":      id,
		"status":  req.Status,
		"changed": changed,
	})
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    changed,
	})
}

func isManageableChannelStatus(status int) bool {
	return status == common.ChannelStatusEnabled || status == common.ChannelStatusManuallyDisabled
}

func equalChannelValue[T comparable](a, b *T) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

// CopyChannel handles cloning an existing channel with its key.
// POST /api/channel/copy/:id
// Optional query params:
//
//	suffix         - string appended to the original name (default "_copy")
//	reset_balance  - bool, when true will reset balance & used_quota to 0 (default true)
func CopyChannel(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiErrorT(c, "Invalid channel ID")
		return
	}

	suffix := c.DefaultQuery("suffix", "_copy")
	resetBalance := true
	if rbStr := c.DefaultQuery("reset_balance", "true"); rbStr != "" {
		if v, err := strconv.ParseBool(rbStr); err == nil {
			resetBalance = v
		}
	}

	// fetch original channel with key
	origin, err := model.GetChannelById(id, true)
	if err != nil {
		common.SysError(common.LogText("failed to get channel by id: %s", err.Error()))
		common.ApiErrorT(c, "Failed to fetch channel. Please try again later")
		return
	}
	if (origin.Type == constant.ChannelTypeTaskPlugin || len(origin.GetSetting().TaskPluginBindings()) > 0) &&
		!canActWithPermission(c, authz.TaskPluginBind) {
		common.ApiErrorT(c, "Task plugin channels require the task_plugin.bind permission")
		return
	}

	// clone channel
	clone := *origin // shallow copy is sufficient as we will overwrite primitives
	clone.Id = 0     // let DB auto-generate
	clone.CreatedTime = common.GetTimestamp()
	clone.Name = origin.Name + suffix
	clone.TestTime = 0
	clone.ResponseTime = 0
	clone.NormalizeGroup()
	if len(clone.GetGroups()) == 0 {
		clone.Status = common.ChannelStatusManuallyDisabled
	}
	if resetBalance {
		clone.Balance = 0
		clone.UsedQuota = 0
	}

	if err := validateChannel(&clone, true); err != nil {
		common.ApiError(c, err)
		return
	}

	// insert
	if err := clone.Insert(); err != nil {
		if errors.Is(err, model.ErrAdtyGroupNotFound) {
			writeChannelMutationError(c, err)
			return
		}
		var msg *common.Message
		if errors.As(err, &msg) {
			common.ApiError(c, msg)
			return
		}
		common.SysError(common.LogText("failed to clone channel: %s", err.Error()))
		common.ApiErrorT(c, "Failed to copy channel. Please try again later")
		return
	}
	_ = model.RefreshChannelCache()
	model.InvalidatePricingCache()
	recordManageAudit(c, "channel.copy", map[string]any{
		"sourceId": id,
		"id":       clone.Id,
		"name":     clone.Name,
	})
	// success
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": gin.H{"id": clone.Id}})
}
