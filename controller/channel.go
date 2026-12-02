package controller

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type OpenAIModel struct {
	ID         string         `json:"id"`
	Object     string         `json:"object"`
	Created    int64          `json:"created"`
	OwnedBy    string         `json:"owned_by"`
	Metadata   map[string]any `json:"metadata,omitempty"`
	Permission []struct {
		ID                 string `json:"id"`
		Object             string `json:"object"`
		Created            int64  `json:"created"`
		AllowCreateEngine  bool   `json:"allow_create_engine"`
		AllowSampling      bool   `json:"allow_sampling"`
		AllowLogprobs      bool   `json:"allow_logprobs"`
		AllowSearchIndices bool   `json:"allow_search_indices"`
		AllowView          bool   `json:"allow_view"`
		AllowFineTuning    bool   `json:"allow_fine_tuning"`
		Organization       string `json:"organization"`
		Group              string `json:"group"`
		IsBlocking         bool   `json:"is_blocking"`
	} `json:"permission"`
	Root   string `json:"root"`
	Parent string `json:"parent"`
}

type OpenAIModelsResponse struct {
	Data    []OpenAIModel `json:"data"`
	Success bool          `json:"success"`
}

func parseStatusFilter(statusParam string) int {
	switch strings.ToLower(statusParam) {
	case "enabled", "1":
		return common.ChannelStatusEnabled
	case "disabled", "0":
		return 0
	default:
		return -1
	}
}

const channelSecretPlaceholder = "[redacted]"

func clearChannelInfo(channel *model.Channel) {
	if channel.ChannelInfo.IsMultiKey {
		channel.ChannelInfo.MultiKeyDisabledReason = nil
		channel.ChannelInfo.MultiKeyDisabledTime = nil
	}
}

func isSensitiveChannelHeaderName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return false
	}
	switch lower {
	case "authorization", "proxy-authorization", "x-api-key", "api-key", "x-goog-api-key",
		"cookie", "set-cookie", "x-auth-token", "x-access-token", "ocp-apim-subscription-key",
		"x-subscription-key", "mj-api-secret":
		return true
	}
	return strings.Contains(lower, "auth") ||
		strings.Contains(lower, "token") ||
		strings.Contains(lower, "secret") ||
		strings.Contains(lower, "key") ||
		strings.Contains(lower, "password") ||
		strings.Contains(lower, "cookie")
}

func sanitizeProxyURLForRead(rawProxy string) string {
	trimmed := strings.TrimSpace(rawProxy)
	if trimmed == "" {
		return rawProxy
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		if strings.Contains(trimmed, "@") {
			return channelSecretPlaceholder
		}
		return rawProxy
	}
	if parsed.User == nil {
		return rawProxy
	}
	username := parsed.User.Username()
	if _, hasPass := parsed.User.Password(); hasPass {
		if username != "" {
			parsed.User = url.UserPassword(username, channelSecretPlaceholder)
		} else {
			parsed.User = url.User(channelSecretPlaceholder)
		}
	} else {
		parsed.User = url.User(channelSecretPlaceholder)
	}
	return parsed.String()
}

func sanitizeChannelSettingForRead(setting *string) {
	if setting == nil || strings.TrimSpace(*setting) == "" {
		return
	}
	var obj map[string]any
	if err := common.UnmarshalJsonStr(*setting, &obj); err != nil || obj == nil {
		return
	}
	rawProxy, ok := obj["proxy"].(string)
	if !ok || strings.TrimSpace(rawProxy) == "" {
		return
	}
	sanitized := sanitizeProxyURLForRead(rawProxy)
	if sanitized == rawProxy {
		return
	}
	obj["proxy"] = sanitized
	if encoded, err := common.Marshal(obj); err == nil {
		s := string(encoded)
		*setting = s
	}
}

func isValidClientHeaderPlaceholderName(name string) bool {
	if name == "" || len(name) > 128 {
		return false
	}
	for i := range len(name) {
		c := name[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			continue
		}
		return false
	}
	return true
}

func isAllowedHeaderPlaceholder(token string) bool {
	if token == "{api_key}" {
		return true
	}
	if strings.HasPrefix(token, "{client_header:") && strings.HasSuffix(token, "}") {
		headerName := token[len("{client_header:") : len(token)-1]
		return isValidClientHeaderPlaceholderName(headerName)
	}
	return false
}

func isSafeHeaderTemplateValue(trimmed string) bool {
	if trimmed == "" || trimmed == channelSecretPlaceholder {
		return true
	}
	// Only explicit safe template placeholders are exempt from redaction:
	// {api_key} or {client_header:<Header-Name>}, optionally prefixed by a plain auth scheme.
	if isAllowedHeaderPlaceholder(trimmed) {
		return true
	}
	if prefix, rest, ok := strings.Cut(trimmed, " "); ok && isAllowedHeaderPlaceholder(strings.TrimSpace(rest)) {
		return isPlainAuthSchemePrefix(prefix)
	}
	return false
}

func isSafeAdvancedCustomAuthValue(trimmed string) bool {
	if trimmed == "" || trimmed == channelSecretPlaceholder || trimmed == "{api_key}" {
		return true
	}
	if prefix, rest, ok := strings.Cut(trimmed, " "); ok && strings.TrimSpace(rest) == "{api_key}" {
		return isPlainAuthSchemePrefix(prefix)
	}
	return false
}

func isPlainAuthSchemePrefix(prefix string) bool {
	if prefix == "" || len(prefix) > 16 {
		return false
	}
	for i := range len(prefix) {
		c := prefix[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
	}
	return true
}

func sanitizeHeaderOverrideForRead(headerOverride *string) {
	if headerOverride == nil || strings.TrimSpace(*headerOverride) == "" {
		return
	}
	var obj map[string]any
	if err := common.UnmarshalJsonStr(*headerOverride, &obj); err != nil || obj == nil {
		return
	}
	changed := false
	for k, v := range obj {
		if !isSensitiveChannelHeaderName(k) {
			continue
		}
		strVal, isStr := v.(string)
		if !isStr {
			if v != nil {
				obj[k] = channelSecretPlaceholder
				changed = true
			}
			continue
		}
		trimmed := strings.TrimSpace(strVal)
		if isSafeHeaderTemplateValue(trimmed) {
			continue
		}
		obj[k] = channelSecretPlaceholder
		changed = true
	}
	if !changed {
		return
	}
	if encoded, err := common.Marshal(obj); err == nil {
		s := string(encoded)
		*headerOverride = s
	}
}

func sanitizeChannelOtherSettingsForRead(otherSettings *string) {
	if otherSettings == nil || strings.TrimSpace(*otherSettings) == "" {
		return
	}
	var obj map[string]any
	if err := common.UnmarshalJsonStr(*otherSettings, &obj); err != nil || obj == nil {
		return
	}
	advCustom, ok := obj["advanced_custom"].(map[string]any)
	if !ok || advCustom == nil {
		return
	}
	routes, ok := advCustom["advanced_routes"].([]any)
	if !ok || len(routes) == 0 {
		return
	}
	changed := false
	for _, rawRoute := range routes {
		route, ok := rawRoute.(map[string]any)
		if !ok || route == nil {
			continue
		}
		auth, ok := route["auth"].(map[string]any)
		if !ok || auth == nil {
			continue
		}
		authType, _ := auth["type"].(string)
		if strings.EqualFold(strings.TrimSpace(authType), "none") {
			continue
		}
		val, hasVal := auth["value"]
		if !hasVal || val == nil {
			continue
		}
		strVal, isStr := val.(string)
		if !isStr {
			auth["value"] = channelSecretPlaceholder
			changed = true
			continue
		}
		if isSafeAdvancedCustomAuthValue(strings.TrimSpace(strVal)) {
			continue
		}
		auth["value"] = channelSecretPlaceholder
		changed = true
	}
	if !changed {
		return
	}
	if encoded, err := common.Marshal(obj); err == nil {
		*otherSettings = string(encoded)
	}
}

func sanitizeParamOverrideForRead(paramOverride *string) {
	if paramOverride == nil || strings.TrimSpace(*paramOverride) == "" {
		return
	}
	var obj map[string]any
	if err := common.UnmarshalJsonStr(*paramOverride, &obj); err != nil || obj == nil {
		return
	}
	ops, ok := obj["operations"].([]any)
	if !ok || len(ops) == 0 {
		return
	}
	changed := false
	for _, rawOp := range ops {
		op, ok := rawOp.(map[string]any)
		if !ok || op == nil {
			continue
		}
		mode, _ := op["mode"].(string)
		if !strings.EqualFold(strings.TrimSpace(mode), "set_header") {
			continue
		}
		path, _ := op["path"].(string)
		if !isSensitiveChannelHeaderName(path) {
			continue
		}
		val, hasVal := op["value"]
		if !hasVal || val == nil {
			continue
		}
		strVal, isStr := val.(string)
		if !isStr {
			op["value"] = channelSecretPlaceholder
			changed = true
			continue
		}
		if isSafeHeaderTemplateValue(strings.TrimSpace(strVal)) {
			continue
		}
		op["value"] = channelSecretPlaceholder
		changed = true
	}
	if !changed {
		return
	}
	if encoded, err := common.Marshal(obj); err == nil {
		s := string(encoded)
		*paramOverride = s
	}
}

func advancedCustomRouteAuthKey(route map[string]any) (method, incomingPath, upstreamPath, authType, authName string) {
	method, _ = route["method"].(string)
	incomingPath, _ = route["incoming_path"].(string)
	upstreamPath, _ = route["upstream_path"].(string)
	if auth, ok := route["auth"].(map[string]any); ok && auth != nil {
		authType, _ = auth["type"].(string)
		authName, _ = auth["name"].(string)
	}
	return strings.ToUpper(strings.TrimSpace(method)), strings.TrimSpace(incomingPath), strings.TrimSpace(upstreamPath),
		strings.ToLower(strings.TrimSpace(authType)), strings.ToLower(strings.TrimSpace(authName))
}

func paramOverrideOpConditionFingerprint(op map[string]any) string {
	logic, _ := op["logic"].(string)
	condJSON := ""
	if conds, exists := op["conditions"]; exists && conds != nil {
		if b, err := common.Marshal(conds); err == nil {
			condJSON = string(b)
		}
	}
	return strings.ToUpper(strings.TrimSpace(logic)) + "|" + condJSON
}

func restoreRedactedOtherSettings(incomingSettings *string, originSettings string) {
	if incomingSettings == nil || strings.TrimSpace(*incomingSettings) == "" || strings.TrimSpace(originSettings) == "" {
		return
	}
	var incomingObj, originObj map[string]any
	if common.UnmarshalJsonStr(*incomingSettings, &incomingObj) != nil || incomingObj == nil ||
		common.UnmarshalJsonStr(originSettings, &originObj) != nil || originObj == nil {
		return
	}
	inAdv, ok1 := incomingObj["advanced_custom"].(map[string]any)
	origAdv, ok2 := originObj["advanced_custom"].(map[string]any)
	if !ok1 || !ok2 || inAdv == nil || origAdv == nil {
		return
	}
	inRoutes, ok1 := inAdv["advanced_routes"].([]any)
	origRoutes, ok2 := origAdv["advanced_routes"].([]any)
	if !ok1 || !ok2 || len(inRoutes) == 0 || len(origRoutes) == 0 {
		return
	}
	usedOrigIdx := make(map[int]bool, len(origRoutes))
	changed := false
	for idx, rawIn := range inRoutes {
		inRoute, ok := rawIn.(map[string]any)
		if !ok || inRoute == nil {
			continue
		}
		inAuth, ok := inRoute["auth"].(map[string]any)
		if !ok || inAuth == nil {
			continue
		}
		valStr, ok := inAuth["value"].(string)
		if !ok || strings.TrimSpace(valStr) != channelSecretPlaceholder {
			continue
		}
		inMethod, inPath, inUp, inType, inName := advancedCustomRouteAuthKey(inRoute)
		restored, found := any(nil), false
		// Prefer the same index when full route identity matches and hasn't been claimed.
		if idx < len(origRoutes) && !usedOrigIdx[idx] {
			if origRoute, ok := origRoutes[idx].(map[string]any); ok && origRoute != nil {
				oMethod, oPath, oUp, oType, oName := advancedCustomRouteAuthKey(origRoute)
				if oMethod == inMethod && oPath == inPath && oUp == inUp && oType == inType && oName == inName {
					if origAuth, ok := origRoute["auth"].(map[string]any); ok && origAuth != nil {
						if origVal, exists := origAuth["value"]; exists && origVal != nil {
							restored, found = origVal, true
							usedOrigIdx[idx] = true
						}
					}
				}
			}
		}
		if !found {
			for oIdx, rawOrig := range origRoutes {
				if usedOrigIdx[oIdx] {
					continue
				}
				origRoute, ok := rawOrig.(map[string]any)
				if !ok || origRoute == nil {
					continue
				}
				oMethod, oPath, oUp, oType, oName := advancedCustomRouteAuthKey(origRoute)
				if oMethod == inMethod && oPath == inPath && oUp == inUp && oType == inType && oName == inName {
					if origAuth, ok := origRoute["auth"].(map[string]any); ok && origAuth != nil {
						if origVal, exists := origAuth["value"]; exists && origVal != nil {
							restored, found = origVal, true
							usedOrigIdx[oIdx] = true
							break
						}
					}
				}
			}
		}
		if !found {
			for oIdx, rawOrig := range origRoutes {
				if usedOrigIdx[oIdx] {
					continue
				}
				origRoute, ok := rawOrig.(map[string]any)
				if !ok || origRoute == nil {
					continue
				}
				oMethod, oPath, _, oType, oName := advancedCustomRouteAuthKey(origRoute)
				if oMethod == inMethod && oPath == inPath && oType == inType && oName == inName {
					if origAuth, ok := origRoute["auth"].(map[string]any); ok && origAuth != nil {
						if origVal, exists := origAuth["value"]; exists && origVal != nil {
							restored, found = origVal, true
							usedOrigIdx[oIdx] = true
							break
						}
					}
				}
			}
		}
		if found {
			inAuth["value"] = restored
			changed = true
		}
	}
	if changed {
		if encoded, err := common.Marshal(incomingObj); err == nil {
			*incomingSettings = string(encoded)
		}
	}
}

func restoreRedactedParamOverride(incomingParamOverride **string, originParamOverride *string) {
	if incomingParamOverride == nil || *incomingParamOverride == nil || strings.TrimSpace(**incomingParamOverride) == "" ||
		originParamOverride == nil || strings.TrimSpace(*originParamOverride) == "" {
		return
	}
	var incomingObj, originObj map[string]any
	if common.UnmarshalJsonStr(**incomingParamOverride, &incomingObj) != nil || incomingObj == nil ||
		common.UnmarshalJsonStr(*originParamOverride, &originObj) != nil || originObj == nil {
		return
	}
	inOps, ok1 := incomingObj["operations"].([]any)
	origOps, ok2 := originObj["operations"].([]any)
	if !ok1 || !ok2 || len(inOps) == 0 || len(origOps) == 0 {
		return
	}
	usedOrigIdx := make(map[int]bool, len(origOps))
	changed := false
	for idx, rawIn := range inOps {
		inOp, ok := rawIn.(map[string]any)
		if !ok || inOp == nil {
			continue
		}
		mode, _ := inOp["mode"].(string)
		if !strings.EqualFold(strings.TrimSpace(mode), "set_header") {
			continue
		}
		path, _ := inOp["path"].(string)
		if !isSensitiveChannelHeaderName(path) {
			continue
		}
		valStr, ok := inOp["value"].(string)
		if !ok || strings.TrimSpace(valStr) != channelSecretPlaceholder {
			continue
		}
		inCond := paramOverrideOpConditionFingerprint(inOp)
		restored, found := any(nil), false
		if idx < len(origOps) && !usedOrigIdx[idx] {
			if origOp, ok := origOps[idx].(map[string]any); ok && origOp != nil {
				oMode, _ := origOp["mode"].(string)
				oPath, _ := origOp["path"].(string)
				if strings.EqualFold(strings.TrimSpace(oMode), "set_header") &&
					strings.EqualFold(strings.TrimSpace(oPath), strings.TrimSpace(path)) &&
					paramOverrideOpConditionFingerprint(origOp) == inCond {
					if origVal, exists := origOp["value"]; exists && origVal != nil {
						restored, found = origVal, true
						usedOrigIdx[idx] = true
					}
				}
			}
		}
		if !found {
			for oIdx, rawOrig := range origOps {
				if usedOrigIdx[oIdx] {
					continue
				}
				origOp, ok := rawOrig.(map[string]any)
				if !ok || origOp == nil {
					continue
				}
				oMode, _ := origOp["mode"].(string)
				oPath, _ := origOp["path"].(string)
				if strings.EqualFold(strings.TrimSpace(oMode), "set_header") &&
					strings.EqualFold(strings.TrimSpace(oPath), strings.TrimSpace(path)) &&
					paramOverrideOpConditionFingerprint(origOp) == inCond {
					if origVal, exists := origOp["value"]; exists && origVal != nil {
						restored, found = origVal, true
						usedOrigIdx[oIdx] = true
						break
					}
				}
			}
		}
		if !found {
			for oIdx, rawOrig := range origOps {
				if usedOrigIdx[oIdx] {
					continue
				}
				origOp, ok := rawOrig.(map[string]any)
				if !ok || origOp == nil {
					continue
				}
				oMode, _ := origOp["mode"].(string)
				oPath, _ := origOp["path"].(string)
				if strings.EqualFold(strings.TrimSpace(oMode), "set_header") &&
					strings.EqualFold(strings.TrimSpace(oPath), strings.TrimSpace(path)) {
					if origVal, exists := origOp["value"]; exists && origVal != nil {
						restored, found = origVal, true
						usedOrigIdx[oIdx] = true
						break
					}
				}
			}
		}
		if found {
			inOp["value"] = restored
			changed = true
		}
	}
	if changed {
		if encoded, err := common.Marshal(incomingObj); err == nil {
			s := string(encoded)
			*incomingParamOverride = &s
		}
	}
}

// sanitizeChannelForRead redacts embedded proxy credentials, sensitive header
// overrides, advanced_custom literal auth values, and sensitive param_override
// set_header values on channel read/list/update responses so ChannelRead users
// never receive plaintext upstream secrets.
func sanitizeChannelForRead(channel *model.Channel) {
	if channel == nil {
		return
	}
	clearChannelInfo(channel)
	sanitizeChannelSettingForRead(channel.Setting)
	sanitizeHeaderOverrideForRead(channel.HeaderOverride)
	sanitizeChannelOtherSettingsForRead(&channel.OtherSettings)
	sanitizeParamOverrideForRead(channel.ParamOverride)
}

// restoreRedactedChannelSecrets restores masked proxy credentials, sensitive
// header_override placeholders, advanced_custom literal auth values, and
// sensitive param_override set_header values sent back unchanged from read
// responses during UpdateChannel so routine edits do not overwrite live
// secrets with "[redacted]".
func restoreRedactedChannelSecrets(channel *PatchChannel, origin *model.Channel, requestData map[string]any) {
	if channel == nil || origin == nil {
		return
	}
	if _, ok := requestData["setting"]; ok && channel.Setting != nil && strings.TrimSpace(*channel.Setting) != "" {
		originProxy := origin.GetSetting().Proxy
		if originProxy != "" {
			sanitizedOriginProxy := sanitizeProxyURLForRead(originProxy)
			var obj map[string]any
			if err := common.UnmarshalJsonStr(*channel.Setting, &obj); err == nil && obj != nil {
				if incomingProxy, hasProxy := obj["proxy"].(string); hasProxy &&
					(incomingProxy == sanitizedOriginProxy || incomingProxy == channelSecretPlaceholder) {
					obj["proxy"] = originProxy
					if encoded, err := common.Marshal(obj); err == nil {
						restored := string(encoded)
						channel.Setting = &restored
					}
				}
			}
		}
	}
	if _, ok := requestData["header_override"]; ok && channel.HeaderOverride != nil && strings.TrimSpace(*channel.HeaderOverride) != "" && origin.HeaderOverride != nil && strings.TrimSpace(*origin.HeaderOverride) != "" {
		var incoming map[string]any
		var origMap map[string]any
		if err := common.UnmarshalJsonStr(*channel.HeaderOverride, &incoming); err == nil && incoming != nil &&
			common.UnmarshalJsonStr(*origin.HeaderOverride, &origMap) == nil && origMap != nil {
			changed := false
			for k, v := range incoming {
				if strVal, ok := v.(string); ok && strings.TrimSpace(strVal) == channelSecretPlaceholder {
					if origVal, exists := origMap[k]; exists {
						incoming[k] = origVal
						changed = true
					}
				}
			}
			if changed {
				if encoded, err := common.Marshal(incoming); err == nil {
					restored := string(encoded)
					channel.HeaderOverride = &restored
				}
			}
		}
	}
	if _, ok := requestData["settings"]; ok {
		restoreRedactedOtherSettings(&channel.OtherSettings, origin.OtherSettings)
	}
	if _, ok := requestData["param_override"]; ok {
		restoreRedactedParamOverride(&channel.ParamOverride, origin.ParamOverride)
	}
}

func channelIDsFromChannels(channels []*model.Channel) []int {
	ids := make([]int, 0, len(channels))
	for _, channel := range channels {
		if channel != nil && channel.Id > 0 {
			ids = append(ids, channel.Id)
		}
	}
	return ids
}

func closeActiveChannelWebSockets(channelIDs []int) {
	service.CloseActiveWebSocketsForChannels(channelIDs, service.ChannelDisabledCloseReason)
}

func applyChannelStatusFilter(query *gorm.DB, statusFilter int) *gorm.DB {
	if statusFilter == common.ChannelStatusEnabled {
		return query.Where("status = ?", common.ChannelStatusEnabled)
	}
	if statusFilter == 0 {
		return query.Where("status != ?", common.ChannelStatusEnabled)
	}
	return query
}

func buildChannelListQuery(group string, statusFilter int, typeFilter int) *gorm.DB {
	query := model.DB.Model(&model.Channel{})
	query = model.ApplyChannelGroupFilter(query, group)
	query = applyChannelStatusFilter(query, statusFilter)
	if typeFilter >= 0 {
		query = query.Where("type = ?", typeFilter)
	}
	return query
}

func GetChannelOps(c *gin.Context) {
	snapshot := model.CurrentRequestPolicy()
	automaticDisable, source := snapshot.AutoDisable, "global"
	if value, present := c.GetQuery("auto_ban"); present {
		autoBan, err := strconv.ParseBool(value)
		if err != nil {
			common.ApiErrorT(c, "Invalid parameters")
			return
		}
		automaticDisable = snapshot.AutoDisable && autoBan
		if snapshot.AutoDisable {
			source = "global_and_channel"
			if !autoBan {
				source = "channel"
			}
		}
	}
	common.ApiSuccess(c, gin.H{
		"retry_times":    snapshot.RetryTimes,
		"request_policy": gin.H{"automatic_disable": automaticDisable, "source": source},
	})
}

func GetChannelDefaultBaseURLs(c *gin.Context) {
	baseURLs := make(map[int]string)
	for channelType, baseURL := range constant.ChannelBaseURLs {
		if baseURL != "" {
			baseURLs[channelType] = baseURL
		}
	}
	common.ApiSuccess(c, baseURLs)
}

func GetAllChannels(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	channelData := make([]*model.Channel, 0)
	idSort, _ := strconv.ParseBool(c.Query("id_sort"))
	sortOptions := model.NewChannelSortOptions(c.Query("sort_by"), c.Query("sort_order"), idSort)
	enableTagMode, _ := strconv.ParseBool(c.Query("tag_mode"))
	groupFilter := model.NormalizeChannelGroupFilter(c.Query("group"))
	statusParam := c.Query("status")
	// statusFilter: -1 all, 1 enabled, 0 disabled (include auto & manual)
	statusFilter := parseStatusFilter(statusParam)
	// type filter
	typeStr := c.Query("type")
	typeFilter := -1
	if typeStr != "" {
		if t, err := strconv.Atoi(typeStr); err == nil {
			typeFilter = t
		}
	}

	var total int64

	if enableTagMode {
		tags, err := model.GetPaginatedChannelTags(buildChannelListQuery(groupFilter, statusFilter, typeFilter), pageInfo.GetStartIdx(), pageInfo.GetPageSize())
		if err != nil {
			common.SysError(common.LogText("failed to get paginated tags: %s", err.Error()))
			common.ApiErrorT(c, "Failed to fetch tags. Please try again later")
			return
		}
		total, err = model.CountChannelTags(buildChannelListQuery(groupFilter, statusFilter, typeFilter))
		if err != nil {
			common.SysError(common.LogText("failed to count tags: %s", err.Error()))
			common.ApiErrorT(c, "Failed to count tags. Please try again later")
			return
		}
		for _, tag := range tags {
			if tag == nil || *tag == "" {
				continue
			}
			var tagChannels []*model.Channel
			err := sortOptions.Apply(buildChannelListQuery(groupFilter, statusFilter, typeFilter).Where("tag = ?", *tag)).
				Omit("key").
				Find(&tagChannels).Error
			if err != nil {
				common.SysError(common.LogText("failed to get channels by tag: %s", err.Error()))
				common.ApiErrorT(c, "Failed to fetch channels with this tag. Please try again later")
				return
			}
			channelData = append(channelData, tagChannels...)
		}
	} else {
		if err := buildChannelListQuery(groupFilter, statusFilter, typeFilter).Count(&total).Error; err != nil {
			common.SysError(common.LogText("failed to count channels: %s", err.Error()))
			common.ApiErrorT(c, "Failed to count channels. Please try again later")
			return
		}

		err := sortOptions.Apply(buildChannelListQuery(groupFilter, statusFilter, typeFilter)).
			Limit(pageInfo.GetPageSize()).
			Offset(pageInfo.GetStartIdx()).
			Omit("key").
			Find(&channelData).Error
		if err != nil {
			common.SysError(common.LogText("failed to get channels: %s", err.Error()))
			common.ApiErrorT(c, "Failed to fetch channels. Please try again later")
			return
		}
	}

	for _, datum := range channelData {
		sanitizeChannelForRead(datum)
	}

	countQuery := buildChannelListQuery(groupFilter, statusFilter, -1)
	var results []struct {
		Type  int64
		Count int64
	}
	if err := countQuery.Select("type, count(*) as count").Group("type").Find(&results).Error; err != nil {
		common.SysError(common.LogText("failed to count channel types: %s", err.Error()))
		common.ApiErrorT(c, "Failed to count channel types. Please try again later")
		return
	}
	typeCounts := make(map[int64]int64)
	for _, r := range results {
		typeCounts[r.Type] = r.Count
	}
	common.ApiSuccess(c, gin.H{
		"items":       channelData,
		"total":       total,
		"page":        pageInfo.GetPage(),
		"page_size":   pageInfo.GetPageSize(),
		"type_counts": typeCounts,
	})
	return
}

func writeChannelSafeError(c *gin.Context, logPrefix string, err error, fallbackKey string) {
	var msg *common.Message
	if errors.As(err, &msg) {
		common.ApiError(c, msg)
		return
	}
	common.SysError(common.LogText("%s: %s", logPrefix, err.Error()))
	common.ApiErrorT(c, fallbackKey)
}

func FixChannelsAbilities(c *gin.Context) {
	success, fails, err := model.FixAbility()
	if err != nil {
		writeChannelSafeError(c, "failed to fix channel abilities", err, "Failed to fix abilities")
		return
	}
	model.InvalidatePricingCache()
	recordManageAudit(c, "channel.fix_abilities", map[string]any{
		"success": success,
		"fails":   fails,
	})
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"success": success,
			"fails":   fails,
		},
	})
}

func SearchChannels(c *gin.Context) {
	keyword := c.Query("keyword")
	group := c.Query("group")
	modelKeyword := c.Query("model")
	statusParam := c.Query("status")
	statusFilter := parseStatusFilter(statusParam)
	idSort, _ := strconv.ParseBool(c.Query("id_sort"))
	sortOptions := model.NewChannelSortOptions(c.Query("sort_by"), c.Query("sort_order"), idSort)
	enableTagMode, _ := strconv.ParseBool(c.Query("tag_mode"))
	channelData := make([]*model.Channel, 0)
	if enableTagMode {
		tags, err := model.SearchTags(keyword, group, modelKeyword, idSort)
		if err != nil {
			writeChannelSafeError(c, "failed to search channel tags", err, "Failed to fetch tags. Please try again later")
			return
		}
		for _, tag := range tags {
			if tag != nil && *tag != "" {
				var tagChannels []*model.Channel
				err := sortOptions.Apply(buildChannelListQuery(group, -1, -1).Where("tag = ?", *tag)).
					Omit("key").
					Find(&tagChannels).Error
				if err != nil {
					writeChannelSafeError(c, "failed to get channels by tag", err, "Failed to fetch channels with this tag. Please try again later")
					return
				}
				channelData = append(channelData, tagChannels...)
			}
		}
	} else {
		channels, err := model.SearchChannels(keyword, group, modelKeyword, idSort, sortOptions)
		if err != nil {
			writeChannelSafeError(c, "failed to search channels", err, "Failed to fetch channels. Please try again later")
			return
		}
		channelData = channels
	}

	if statusFilter == common.ChannelStatusEnabled || statusFilter == 0 {
		filtered := make([]*model.Channel, 0, len(channelData))
		for _, ch := range channelData {
			if statusFilter == common.ChannelStatusEnabled && ch.Status != common.ChannelStatusEnabled {
				continue
			}
			if statusFilter == 0 && ch.Status == common.ChannelStatusEnabled {
				continue
			}
			filtered = append(filtered, ch)
		}
		channelData = filtered
	}

	// calculate type counts for search results
	typeCounts := make(map[int64]int64)
	for _, channel := range channelData {
		typeCounts[int64(channel.Type)]++
	}

	typeParam := c.Query("type")
	typeFilter := -1
	if typeParam != "" {
		if tp, err := strconv.Atoi(typeParam); err == nil {
			typeFilter = tp
		}
	}

	if typeFilter >= 0 {
		filtered := make([]*model.Channel, 0, len(channelData))
		for _, ch := range channelData {
			if ch.Type == typeFilter {
				filtered = append(filtered, ch)
			}
		}
		channelData = filtered
	}

	pageInfo := common.GetPageQuery(c)
	pageSize := pageInfo.GetPageSize()

	pagedData := make([]*model.Channel, 0)
	var total int
	if enableTagMode {
		// 一页里的单位是标签。按渠道条数切片会把同一个标签拆到两页，聚合后缺渠道。
		tagGroups := groupChannelsByTag(channelData)
		total = len(tagGroups)
		startIdx := pageInfo.GetStartIdx()
		if startIdx >= 0 && startIdx < total {
			endIdx := startIdx + min(pageSize, total-startIdx)
			for _, groupChannels := range tagGroups[startIdx:endIdx] {
				pagedData = append(pagedData, groupChannels...)
			}
		}
	} else {
		total = len(channelData)
		startIdx := pageInfo.GetStartIdx()
		if startIdx >= 0 && startIdx < total {
			endIdx := startIdx + min(pageSize, total-startIdx)
			pagedData = channelData[startIdx:endIdx]
		}
	}

	for _, datum := range pagedData {
		sanitizeChannelForRead(datum)
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"items":       pagedData,
			"total":       total,
			"type_counts": typeCounts,
		},
	})
	return
}

// groupChannelsByTag keeps every channel of one tag together, in the order the
// search already returned the tags.
func groupChannelsByTag(channels []*model.Channel) [][]*model.Channel {
	groups := make([][]*model.Channel, 0)
	indexByTag := make(map[string]int)
	for _, channel := range channels {
		tag := ""
		if channel != nil && channel.Tag != nil {
			tag = *channel.Tag
		}
		index, ok := indexByTag[tag]
		if !ok {
			index = len(groups)
			indexByTag[tag] = index
			groups = append(groups, nil)
		}
		groups[index] = append(groups[index], channel)
	}
	return groups
}

func GetChannel(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiErrorT(c, "Invalid channel ID")
		return
	}
	channel, err := model.GetChannelById(id, false)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			common.ApiErrorT(c, "Channel does not exist")
			return
		}
		writeChannelSafeError(c, "failed to get channel", err, "Failed to fetch channel. Please try again later")
		return
	}
	if channel != nil {
		sanitizeChannelForRead(channel)
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    channel,
	})
	return
}

// GetChannelKey 获取渠道密钥（需要通过安全验证中间件）
// 此函数依赖 SecureVerificationRequired 中间件，确保用户已通过安全验证
func GetChannelKey(c *gin.Context) {
	if c.GetBool("use_access_token") {
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("Browser session required for security verification."), gin.H{"code": "AUTH_SESSION_REQUIRED"})
		return
	}
	channelId, err := strconv.Atoi(c.Param("id"))
	if err != nil || channelId <= 0 {
		common.ApiErrorT(c, "Invalid channel ID")
		return
	}

	// 获取渠道信息（包含密钥）
	channel, err := model.GetChannelById(channelId, true)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		common.ApiErrorT(c, "Channel does not exist")
		return
	}
	if err != nil {
		writeSecurityOperationError(c, err)
		return
	}

	// 记录操作审计日志（高危：查看渠道密钥，审计意图必须落库成功才放行明文密钥 — R11-014）
	if !recordManageAudit(c, "channel.key_view", map[string]any{
		"id":   channelId,
		"name": channel.Name,
	}) {
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Service temporarily unavailable"))
		return
	}

	// 返回渠道密钥
	common.ApiSuccessT(c, "Fetched successfully", map[string]any{
		"key": channel.Key,
	})
}

// maxTaskExtendPluginKeys bounds the plugins one New API channel can be
// extended with; it comfortably covers every built-in and installed plugin.
const maxTaskExtendPluginKeys = 32

func validateChannelGroups(groups []string) error {
	for _, group := range groups {
		if model.IsReservedAdtyGroupID(group) {
			return common.NewMessage("Group {{group}} is reserved and cannot be used", map[string]any{"group": strings.ToLower(strings.TrimSpace(group))})
		}
	}
	return nil
}

func writeChannelMutationError(c *gin.Context, err error) {
	if errors.Is(err, model.ErrAdtyGroupNotFound) {
		common.ApiErrorT(c, "Group not found")
		return
	}
	common.ApiError(c, err)
}

func channelGroupsEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) == 0 {
		return true
	}
	sa := slices.Clone(a)
	sb := slices.Clone(b)
	slices.Sort(sa)
	slices.Sort(sb)
	return slices.Equal(sa, sb)
}

// validateChannel 通用的渠道校验函数
func validateChannel(channel *model.Channel, isAdd bool) error {
	if channel == nil {
		return common.NewMessage("Channel cannot be empty")
	}
	// R10-P2-06: Enforce the 23-type active catalog on creation and 27 retained
	// backend constants on update so retired/unknown integer channel types cannot be persisted.
	if isAdd {
		if !constant.IsActiveChannelType(channel.Type) {
			return common.NewMessage("Invalid parameters")
		}
	} else if channel.Type != 0 && !constant.IsSupportedChannelType(channel.Type) {
		return common.NewMessage("Invalid parameters")
	}

	if cost := channel.SupplyCostMultiplier; cost != nil && (math.IsNaN(*cost) || math.IsInf(*cost, 0) || *cost < 0 || decimal.NewFromFloat(*cost).Exponent() < -3) {
		return common.NewMessage("Enter a non-negative multiplier with up to three decimal places.")
	}

	rawGroup := channel.Group
	channel.NormalizeGroup()
	groups := channel.GetGroups()
	if isAdd && len(groups) == 0 {
		return model.ErrChannelNoGroup
	}
	if !isAdd && rawGroup != "" && len(groups) == 0 {
		return model.ErrChannelNoGroup
	}
	if err := validateChannelGroups(groups); err != nil {
		return err
	}

	// 校验 channel settings
	if err := channel.ValidateSettings(); err != nil {
		return common.NewMessage("Invalid channel settings format: {{error}}", map[string]any{"error": err.Error()})
	}
	if channel.Type == constant.ChannelTypeTaskPlugin {
		pluginKey := strings.TrimSpace(channel.GetSetting().TaskPluginKey)
		if pluginKey == "" {
			return common.NewMessage("Task plugin key is required")
		}
		if len(pluginKey) > 30 {
			return common.NewMessage("Task plugin key must not exceed 30 characters")
		}
		plugin, ok := jsplugin.DefaultRegistry.Get(pluginKey)
		if !ok {
			return common.NewMessage("Task plugin {{key}} is not registered", map[string]any{"key": pluginKey})
		}
		if channel.BaseURL == nil || strings.TrimSpace(*channel.BaseURL) == "" {
			// The plugin default is persisted onto the channel instead of being
			// resolved per request, so the destination host stays an auditable
			// channel property that only an administrator edit can change.
			if plugin.Meta.BaseURL == "" {
				return common.NewMessage("Base URL is required for task plugin channels")
			}
			defaultBaseURL := plugin.Meta.BaseURL
			channel.BaseURL = &defaultBaseURL
		}
	}

	setting := channel.GetSetting()
	if channel.Type != constant.ChannelTypeNewAPI && len(setting.TaskExtendPluginKeys) > 0 {
		return common.NewMessage("task_extend_plugin_keys is only supported on New API channels")
	}
	if channel.Type == constant.ChannelTypeNewAPI {
		if len(setting.TaskExtendPluginKeys) > maxTaskExtendPluginKeys {
			return common.NewMessage("task_extend_plugin_keys must not exceed {{limit}} plugins", map[string]any{"limit": maxTaskExtendPluginKeys})
		}
		// The single key stays valid on a New API channel, so both bindings are
		// checked as one set.
		keys := setting.TaskExtendPluginKeys
		if setting.TaskPluginKey != "" {
			keys = append([]string{setting.TaskPluginKey}, keys...)
		}
		bound := make(map[string]struct{}, len(keys))
		for _, key := range keys {
			if key == "" || key != strings.TrimSpace(key) {
				return common.NewMessage("Task plugin key {{key}} is invalid", map[string]any{"key": key})
			}
			if len(key) > 30 {
				return common.NewMessage("Task plugin key must not exceed 30 characters")
			}
			if _, duplicate := bound[key]; duplicate {
				return common.NewMessage("Task plugin {{key}} is bound more than once", map[string]any{"key": key})
			}
			plugin, ok := jsplugin.DefaultRegistry.Get(key)
			if !ok {
				return common.NewMessage("Task plugin {{key}} is not registered", map[string]any{"key": key})
			}
			if !plugin.Meta.SupportsUpstream(jsplugin.UpstreamKindNewAPI) {
				return common.NewMessage("Task plugin {{key}} does not support a New API upstream and cannot be bound to a New API channel", map[string]any{"key": key})
			}
			bound[key] = struct{}{}
		}
	}

	if channel.Type == constant.ChannelTypeNewAPI && strings.TrimSpace(channel.GetBaseURL()) == "" {
		return common.NewMessage("New API channel base URL cannot be empty")
	}
	if channel.Type == constant.ChannelTypeVLLM && strings.TrimSpace(channel.GetBaseURL()) == "" {
		return common.NewMessage("vLLM channel base URL cannot be empty")
	}
	if channel.Type == constant.ChannelTypeSGLang && strings.TrimSpace(channel.GetBaseURL()) == "" {
		return common.NewMessage("SGLang channel base URL cannot be empty")
	}

	// 如果是添加操作，检查 channel 和 key 是否为空
	if isAdd {
		if channel.Key == "" {
			return common.NewMessage("Channel cannot be empty")
		}
	}
	// abilities.model 是 varchar(255)。更新也要先拒绝，避免渠道行已经写上超长模型名、能力表再插入失败。
	for _, m := range channel.GetModels() {
		if len(m) > 255 {
			return common.NewMessage("Model name is too long: {{model}}", map[string]any{"model": m})
		}
	}

	// VertexAI 特殊校验
	if channel.Type == constant.ChannelTypeVertexAi {
		if channel.Other == "" {
			return common.NewMessage("Deployment region cannot be empty")
		}

		regionMap, err := common.StrToMap(channel.Other)
		if err != nil {
			return common.NewMessage("Deployment region must be valid JSON, for example {{example}}", map[string]any{"example": `{"default": "us-central1", "region2": "us-east1"}`})
		}

		if regionMap["default"] == nil {
			return common.NewMessage("Deployment region must include a default field")
		}

		switch channel.GetOtherSettings().VertexAPIVersion {
		case "", "v1", "v1beta1":
		default:
			return common.NewMessage("Vertex AI API version must be v1 or v1beta1")
		}
	}

	// Codex OAuth key validation (optional, only when JSON object is provided)
	if channel.Type == constant.ChannelTypeCodex {
		trimmedKey := strings.TrimSpace(channel.Key)
		if isAdd || trimmedKey != "" {
			if !strings.HasPrefix(trimmedKey, "{") {
				return common.NewMessage("Codex key must be a valid JSON object")
			}
			var keyMap map[string]any
			if err := common.Unmarshal([]byte(trimmedKey), &keyMap); err != nil {
				return common.NewMessage("Codex key must be a valid JSON object")
			}
			if v, ok := keyMap["access_token"]; !ok || v == nil || strings.TrimSpace(fmt.Sprintf("%v", v)) == "" {
				return common.NewMessage("Codex key JSON must include access_token")
			}
			if v, ok := keyMap["account_id"]; !ok || v == nil || strings.TrimSpace(fmt.Sprintf("%v", v)) == "" {
				return common.NewMessage("Codex key JSON must include account_id")
			}
		}
	}

	return nil
}
